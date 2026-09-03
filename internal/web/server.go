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

	"github.com/user/sysinfogo/internal/cpu"
	"github.com/user/sysinfogo/internal/diagnostic"
	"github.com/user/sysinfogo/internal/gpu"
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

// maxHistoryPoints limits the number of data points per metric key.
const maxHistoryPoints = 50

// maxHistoryKeys limits the total number of unique keys to prevent unbounded map growth (e.g. Docker veth interfaces).
const maxHistoryKeys = 100

// safeDeviceRegex allows a bare block-device name (sda, nvme0n1, pd0, disk0),
// optionally prefixed with "/dev/". No embedded slashes, so path traversal into
// the smartctl argument is impossible.
var safeDeviceRegex = regexp.MustCompile(`^(/dev/)?[A-Za-z0-9][A-Za-z0-9_.-]*$`)

type Server struct {
	host      string
	port      string
	isAdmin   bool
	collect   func(ctx context.Context) (map[string]any, []output.Warning)
	dataMutex sync.RWMutex
	lastData  map[string]any

	bgNetHistory bool
	netHistory   map[string][]float64
	tempHistory  map[string][]float64
	fanHistory   map[string][]float64

	rates *metrics.Tracker
}

func NewServer(host string, port string, isAdmin bool, bgNetHistory bool, collect func(ctx context.Context) (map[string]any, []output.Warning)) *Server {
	return &Server{
		host:         host,
		port:         port,
		isAdmin:      isAdmin,
		collect:      collect,
		bgNetHistory: bgNetHistory,
		netHistory:   make(map[string][]float64),
		tempHistory:  make(map[string][]float64),
		fanHistory:   make(map[string][]float64),
		rates:        metrics.NewTracker(),
	}
}

func (s *Server) Start(ctx context.Context, interval time.Duration) error {
	// Start collector loop
	go s.collectorLoop(ctx, interval)

	// Setup HTTP Handlers
	mux := http.NewServeMux()

	// Serve static files
	staticContent, err := fs.Sub(staticFS, "static")
	if err != nil {
		return err
	}
	mux.Handle("/", http.FileServer(http.FS(staticContent)))

	// API endpoints
	mux.HandleFunc("/api/info", s.handleAPI)
	mux.HandleFunc("/api/locale", s.handleLocale)
	mux.HandleFunc("/api/process/terminate", s.handleProcessKill)
	mux.HandleFunc("/api/smart", s.handleSmart)
	mux.HandleFunc("/api/network/history", s.handleNetworkHistory)
	mux.HandleFunc("/api/temp/history", s.handleTempHistory)
	mux.HandleFunc("/api/fan/history", s.handleFanHistory)
	mux.HandleFunc("/api/export/txt", s.handleExportTXT)
	mux.HandleFunc("/api/export/csv", s.handleExportCSV)
	mux.HandleFunc("/api/export/html", s.handleExportHTML)
	mux.HandleFunc("/api/diagnostic", s.handleDiagnostic)

	bindAddr := s.host + ":" + s.port
	if s.host == "" {
		bindAddr = ":" + s.port
	}

	// Fix 9: HTTP server timeouts to prevent Slowloris attacks and goroutine leaks.
	server := &http.Server{
		Addr:           bindAddr,
		Handler:        mux,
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

// appendHistory appends a value to a history slice, keeping it bounded to maxHistoryPoints.
func appendHistory(hist []float64, val float64) []float64 {
	hist = append(hist, val)
	if len(hist) > maxHistoryPoints {
		hist = hist[1:]
	}
	return hist
}

func (s *Server) updateData(ctx context.Context) {
	ctxTimeout, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	data, warnings := s.collect(ctxTimeout)

	now := time.Now()

	// Lock before touching shared state (netHistory, tempHistory, fanHistory, rates).
	s.dataMutex.Lock()
	defer s.dataMutex.Unlock()

	netInfo, _ := data["network"].(*network.Info)
	metrics.ApplyNetwork(s.rates, netInfo, now)
	if storageInfo, ok := data["storage"].(*storage.Info); ok {
		metrics.ApplyStorage(s.rates, storageInfo, now)
	}

	if s.bgNetHistory && netInfo != nil {
		for _, iface := range netInfo.Interfaces {
			if _, known := s.netHistory[iface.Name]; !known && len(s.netHistory) >= maxHistoryKeys {
				continue
			}
			s.netHistory[iface.Name] = appendHistory(s.netHistory[iface.Name], iface.SpeedRecvMbps+iface.SpeedSentMbps)
		}
	}

	if s.bgNetHistory {
		if cInfo, ok := data["cpu"].(*cpu.Info); ok {
			if cInfo.PackageTemp > 0 {
				s.tempHistory["cpu"] = appendHistory(s.tempHistory["cpu"], cInfo.PackageTemp)
			}
			if cInfo.FanSpeedRPM > 0 && len(s.fanHistory) < maxHistoryKeys {
				s.fanHistory["cpu"] = appendHistory(s.fanHistory["cpu"], float64(cInfo.FanSpeedRPM))
			}
		}
		if gInfo, ok := data["gpu"].(*gpu.Info); ok {
			for _, item := range gInfo.GPUs {
				key := "gpu_" + item.Name
				if item.TempC > 0 && len(s.tempHistory) < maxHistoryKeys {
					s.tempHistory[key] = appendHistory(s.tempHistory[key], item.TempC)
				}
				if (item.FanSpeedRPM > 0 || item.FanSpeedPct > 0) && len(s.fanHistory) < maxHistoryKeys {
					val := float64(item.FanSpeedRPM)
					if val == 0 {
						val = item.FanSpeedPct
					}
					s.fanHistory[key] = appendHistory(s.fanHistory[key], val)
				}
			}
		}
		if sInfo, ok := data["storage"].(*storage.Info); ok {
			for _, disk := range sInfo.Disks {
				if disk.TempC > 0 && len(s.tempHistory) < maxHistoryKeys {
					key := "disk_" + disk.Model
					s.tempHistory[key] = appendHistory(s.tempHistory[key], float64(disk.TempC))
				}
			}
		}
	}

	data["warnings"] = warnings
	data["timestamp"] = now.Format("15:04:05")

	s.lastData = data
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
		SectionOrder: []string{"summary", "cpu", "memory", "storage", "gpu", "network", "motherboard", "processes", "battery"},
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

func (s *Server) handleNetworkHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	s.dataMutex.RLock()
	defer s.dataMutex.RUnlock()

	if !s.bgNetHistory {
		w.Write([]byte("{}"))
		return
	}
	json.NewEncoder(w).Encode(s.netHistory)
}

func (s *Server) handleDiagnostic(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	res := diagnostic.Run(r.Context())
	json.NewEncoder(w).Encode(res)
}

func (s *Server) handleTempHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	s.dataMutex.RLock()
	defer s.dataMutex.RUnlock()

	if !s.bgNetHistory {
		w.Write([]byte("{}"))
		return
	}
	json.NewEncoder(w).Encode(s.tempHistory)
}

func (s *Server) handleFanHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	s.dataMutex.RLock()
	defer s.dataMutex.RUnlock()

	if !s.bgNetHistory {
		w.Write([]byte("{}"))
		return
	}
	json.NewEncoder(w).Encode(s.fanHistory)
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
