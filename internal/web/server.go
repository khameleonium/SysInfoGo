package web

import (
	"context"
	"embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/user/sysinfogo/internal/collect"
	"github.com/user/sysinfogo/internal/diagnostic"
	"github.com/user/sysinfogo/internal/locale"
	"github.com/user/sysinfogo/internal/metrics"
	"github.com/user/sysinfogo/internal/network"
	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/processes"
	"github.com/user/sysinfogo/internal/render"
	"github.com/user/sysinfogo/internal/storage"
	"github.com/user/sysinfogo/internal/summary"
)

//go:embed static/*
var staticFS embed.FS

// safeDeviceRegex allows a bare block-device name (sda, nvme0n1, pd0, disk0),
// optionally prefixed with "/dev/". No embedded slashes, so path traversal into
// the smartctl argument is impossible.
var safeDeviceRegex = regexp.MustCompile(`^(/dev/)?[A-Za-z0-9][A-Za-z0-9_.-]*$`)

type Server struct {
	host      string
	port      string
	isAdmin   bool
	interval  time.Duration
	collect   func(ctx context.Context) (map[string]any, []output.Warning)
	dataMutex sync.RWMutex
	lastData  map[string]any
	rates     *metrics.Tracker

	diagMu   sync.Mutex
	lastDiag time.Time
}

func NewServer(host, port string, isAdmin bool, collect func(ctx context.Context) (map[string]any, []output.Warning)) *Server {
	return &Server{
		host:    host,
		port:    port,
		isAdmin: isAdmin,
		collect: collect,
		rates:   metrics.NewTracker(),
	}
}

func (s *Server) Start(ctx context.Context, interval time.Duration) error {
	s.interval = interval
	go s.collectorLoop(ctx, interval)

	mux := http.NewServeMux()

	staticContent, err := fs.Sub(staticFS, "static")
	if err != nil {
		return err
	}
	mux.Handle("/", http.FileServer(http.FS(staticContent)))

	mux.HandleFunc("/api/info", s.handleAPI)
	mux.HandleFunc("/api/locale", s.handleLocale)
	mux.HandleFunc("/api/process/terminate", s.handleProcessKill)
	mux.HandleFunc("/api/smart", s.handleSmart)
	mux.HandleFunc("/api/export/txt", s.handleExportTXT)
	mux.HandleFunc("/api/export/csv", s.handleExportCSV)
	mux.HandleFunc("/api/export/html", s.handleExportHTML)
	mux.HandleFunc("/api/diagnostic", s.handleDiagnostic)

	bindAddr := s.host + ":" + s.port
	if s.host == "" {
		bindAddr = ":" + s.port
	}

	// HTTP server timeouts guard against Slowloris and goroutine leaks.
	server := &http.Server{
		Addr:           bindAddr,
		Handler:        securityHeaders(mux),
		ReadTimeout:    10 * time.Second,
		WriteTimeout:   30 * time.Second,
		IdleTimeout:    60 * time.Second,
		MaxHeaderBytes: 1 << 20, // 1 MB
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdownCtx)
	}()

	displayHost := s.host
	if displayHost == "0.0.0.0" || displayHost == "" {
		displayHost = "localhost"
	}
	fmt.Printf("Web Dashboard is running at http://%s:%s\n", displayHost, s.port)
	if s.host == "127.0.0.1" {
		fmt.Println("(Режим: Чисто локальный доступ / Localhost only)")
	}
	// Fix 2: Warn about network exposure when binding to all interfaces.
	if s.host == "0.0.0.0" || s.host == "" {
		fmt.Println("⚠️  Внимание: Web Dashboard доступен из сети.")
		fmt.Println("   Завершение процессов ограничено только локальным доступом.")
	}
	fmt.Println("Press Ctrl+C to stop.")

	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *Server) collectorLoop(ctx context.Context, interval time.Duration) {
	// Initial collection
	s.updateData(ctx)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.updateData(ctx)
		}
	}
}

func (s *Server) updateData(ctx context.Context) {
	ctxTimeout, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	data, warnings := s.collect(ctxTimeout)
	now := time.Now()

	if netInfo, ok := data["network"].(*network.Info); ok {
		metrics.ApplyNetwork(s.rates, netInfo, now)
	}
	if storageInfo, ok := data["storage"].(*storage.Info); ok {
		metrics.ApplyStorage(s.rates, storageInfo, now)
	}

	data["warnings"] = warnings
	data["timestamp"] = now.Format("15:04:05")
	data["interval_ms"] = s.interval.Milliseconds()

	s.dataMutex.Lock()
	s.lastData = data
	s.dataMutex.Unlock()
}

// securityHeaders adds a restrictive CSP (the dashboard is fully self-contained)
// and a few standard hardening headers.
func securityHeaders(next http.Handler) http.Handler {
	const csp = "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; base-uri 'none'; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request) {
	s.dataMutex.RLock()
	data := s.lastData
	s.dataMutex.RUnlock()

	if data == nil {
		http.Error(w, "Data not ready", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func (s *Server) handleLocale(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(locale.GetDictionary())
}

func (s *Server) getAggrData() *output.AggregatedData {
	s.dataMutex.RLock()
	data := s.lastData
	s.dataMutex.RUnlock()

	if data == nil {
		return nil
	}

	warns := []output.Warning{}
	if w, ok := data["warnings"].([]output.Warning); ok {
		warns = w
	}

	host := "unknown"
	if sum, ok := data["summary"].(*summary.Info); ok {
		host = sum.Hostname
	}

	return &output.AggregatedData{
		Timestamp:    time.Now().UTC().Format(time.RFC3339),
		Hostname:     host,
		OS:           fmt.Sprintf("%s %s", runtime.GOOS, runtime.GOARCH),
		IsAdmin:      s.isAdmin,
		SectionOrder: collect.Names,
		Sections:     data,
		Warnings:     warns,
	}
}

func (s *Server) handleExportTXT(w http.ResponseWriter, r *http.Request) {
	aggr := s.getAggrData()
	if aggr == nil {
		http.Error(w, "Data not ready", http.StatusServiceUnavailable)
		return
	}
	formatter := render.NewTextFormatter(false, true, "auto", true) // verbose=false, noColor=true, allProcesses=true
	txt := formatter.Format(aggr)

	w.Header().Set("Content-Disposition", "attachment; filename=sysinfo_report.txt")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(txt))
}

// Fix 13: Use encoding/csv.Writer for proper CSV escaping of special characters.
func (s *Server) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	aggr := s.getAggrData()
	if aggr == nil {
		http.Error(w, "Data not ready", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Disposition", "attachment; filename=sysinfo_processes.csv")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")

	csvWriter := csv.NewWriter(w)
	defer csvWriter.Flush()

	csvWriter.Write([]string{"PID", "Name", "CPU_Pct", "Mem_Pct", "User"})

	if proc, ok := aggr.Sections["processes"].(*processes.Info); ok {
		for _, p := range proc.Processes {
			csvWriter.Write([]string{
				strconv.Itoa(int(p.PID)),
				p.Name,
				fmt.Sprintf("%.1f", p.CPU),
				fmt.Sprintf("%.1f", p.Memory),
				p.User,
			})
		}
	}
}

// Fix 10: Generate HTML in memory buffer instead of a temp file to avoid TOCTOU and parallel request issues.
func (s *Server) handleExportHTML(w http.ResponseWriter, r *http.Request) {
	aggr := s.getAggrData()
	if aggr == nil {
		http.Error(w, "Data not ready", http.StatusServiceUnavailable)
		return
	}

	content, err := GenerateHTMLBytes(aggr.Sections)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Disposition", "attachment; filename=sysinfo_report.html")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(content)
}

// isLocalRequest checks if the HTTP request originates from localhost.
func isLocalRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

// Fix 2: Restrict process kill to localhost-only access.
func (s *Server) handleProcessKill(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Security: only allow process termination from localhost.
	if !isLocalRequest(r) {
		http.Error(w, "Завершение процессов доступно только с локальной машины", http.StatusForbidden)
		return
	}

	pidStr := r.URL.Query().Get("pid")
	if pidStr == "" {
		http.Error(w, "pid is required", http.StatusBadRequest)
		return
	}
	pid, err := strconv.Atoi(pidStr)
	if err != nil {
		http.Error(w, "invalid pid", http.StatusBadRequest)
		return
	}
	if pid == os.Getpid() {
		http.Error(w, "Cannot kill sysinfogo process", http.StatusForbidden)
		return
	}
	p, err := os.FindProcess(pid)
	if err == nil {
		err = p.Kill()
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"ok"}`))
}

// Fix 1: Validate device parameter to prevent command injection.
func (s *Server) handleSmart(w http.ResponseWriter, r *http.Request) {
	device := r.URL.Query().Get("device")
	if device == "" {
		http.Error(w, "device is required", http.StatusBadRequest)
		return
	}

	// Security: only allow safe device names; reject anything path-like.
	if len(device) > 128 || strings.Contains(device, "..") || !safeDeviceRegex.MatchString(device) {
		http.Error(w, "invalid device name", http.StatusBadRequest)
		return
	}

	report := storage.GetSmartReportForDevice(r.Context(), device)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(report))
}

// handleDiagnostic runs the full sensor/permission scan. It is expensive, so it
// is throttled to once every 3 seconds regardless of caller.
func (s *Server) handleDiagnostic(w http.ResponseWriter, r *http.Request) {
	s.diagMu.Lock()
	tooSoon := time.Since(s.lastDiag) < 3*time.Second
	if !tooSoon {
		s.lastDiag = time.Now()
	}
	s.diagMu.Unlock()
	if tooSoon {
		http.Error(w, "diagnostic is throttled, retry shortly", http.StatusTooManyRequests)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(diagnostic.Run(r.Context())); err != nil {
		return
	}
}

// GenerateHTMLBytes creates a standalone HTML report in memory.
func GenerateHTMLBytes(data map[string]any) ([]byte, error) {
	indexBytes, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		return nil, fmt.Errorf("failed to read index.html: %w", err)
	}

	cssBytes, err := staticFS.ReadFile("static/style.css")
	if err != nil {
		return nil, fmt.Errorf("failed to read style.css: %w", err)
	}

	jsBytes, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		return nil, fmt.Errorf("failed to read app.js: %w", err)
	}

	jsonData, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal data: %w", err)
	}

	htmlContent := string(indexBytes)
	htmlContent = strings.Replace(htmlContent,
		`<link rel="stylesheet" href="style.css">`,
		fmt.Sprintf("<style>\n%s\n</style>", cssBytes), 1)
	htmlContent = strings.Replace(htmlContent,
		`<script src="app.js"></script>`,
		fmt.Sprintf("<script>\n%s\n</script>", jsBytes), 1)
	htmlContent = strings.Replace(htmlContent,
		`<script id="injected-data" type="application/json"></script>`,
		fmt.Sprintf(`<script id="injected-data" type="application/json">%s</script>`, jsonData), 1)

	return []byte(htmlContent), nil
}
