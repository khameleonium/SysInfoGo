package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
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
	"github.com/user/sysinfogo/internal/power"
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
	csrfToken string

	diagMu       sync.Mutex
	diagInFlight bool
	lastDiag     time.Time

	powerMu       sync.Mutex
	powerInFlight bool
	lastPower     time.Time

	smartSem chan struct{}
}

func generateCSRFToken() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func NewServer(host, port string, isAdmin bool, collect func(ctx context.Context) (map[string]any, []output.Warning)) *Server {
	return &Server{
		host:      host,
		port:      port,
		isAdmin:   isAdmin,
		collect:   collect,
		rates:     metrics.NewTracker(),
		csrfToken: generateCSRFToken(),
		smartSem:  make(chan struct{}, 2),
	}
}

func (s *Server) Start(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	s.interval = interval

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	go s.collectorLoop(runCtx, interval)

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
	mux.HandleFunc("/api/power", s.handlePower)

	bindHost := s.host
	if bindHost == "" {
		bindHost = "0.0.0.0"
	}
	bindAddr := net.JoinHostPort(bindHost, s.port)

	// HTTP server timeouts guard against Slowloris and goroutine leaks.
	server := &http.Server{
		Addr:              bindAddr,
		Handler:           s.securityMiddleware(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB
	}

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-runCtx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx) // best-effort graceful drain
	}()

	displayHost := s.host
	if displayHost == "0.0.0.0" || displayHost == "" {
		displayHost = "localhost"
	}
	fmt.Printf("Web Dashboard is running at http://%s\n", net.JoinHostPort(displayHost, s.port))
	if isLoopbackHost(s.host) {
		fmt.Println("(Режим: Чисто локальный доступ / Localhost only)")
	}
	if s.host == "0.0.0.0" || s.host == "" || s.host == "::" {
		fmt.Println("⚠️  Внимание: Web Dashboard доступен из сети.")
		fmt.Println("   Завершение процессов ограничено только локальным доступом.")
	}
	fmt.Println("Press Ctrl+C to stop.")

	err = server.ListenAndServe()
	cancelRun()
	<-shutdownDone
	if err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *Server) collectorLoop(ctx context.Context, interval time.Duration) {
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
	timeout := 5 * time.Second
	if s.interval > timeout {
		timeout = s.interval
	}
	ctxTimeout, cancel := context.WithTimeout(ctx, timeout)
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

func isLoopbackHost(h string) bool {
	h = strings.ToLower(strings.TrimSpace(h))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
}

func hostWithoutPort(hostport string) string {
	h, _, err := net.SplitHostPort(hostport)
	if err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(hostport, "[]")
}

// securityMiddleware adds restrictive security headers (including clickjacking
// and DNS-rebinding defenses) and disables caching on API routes.
func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	const csp = "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	localOnly := isLoopbackHost(s.host)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Guard against DNS rebinding when bound locally: only accept loopback
		// Host headers.
		if localOnly && !isLoopbackHost(hostWithoutPort(r.Host)) {
			http.Error(w, "Invalid Host header", http.StatusForbidden)
			return
		}

		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func requireGET(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	return true
}

func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request) {
	if !requireGET(w, r) {
		return
	}
	s.dataMutex.RLock()
	data := s.lastData
	s.dataMutex.RUnlock()

	if data == nil {
		http.Error(w, "Данные ещё собираются, повторите запрос", http.StatusServiceUnavailable)
		return
	}

	// Copy top-level map so we can attach per-request capability flags without
	// mutating shared s.lastData or exposing the CSRF token to remote clients.
	resp := make(map[string]any, len(data)+2)
	for k, v := range data {
		resp[k] = v
	}
	if isLocalRequest(r) && isLoopbackHost(hostWithoutPort(r.Host)) {
		resp["can_kill"] = true
		resp["csrf_token"] = s.csrfToken
	} else {
		resp["can_kill"] = false
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleLocale(w http.ResponseWriter, r *http.Request) {
	if !requireGET(w, r) {
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(locale.GetDictionary())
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
	if !requireGET(w, r) {
		return
	}
	aggr := s.getAggrData()
	if aggr == nil {
		http.Error(w, "Данные ещё не готовы", http.StatusServiceUnavailable)
		return
	}
	// useColor=false, verbose=false, units="auto", allProcesses=true
	formatter := render.NewTextFormatter(false, false, "auto", true)
	txt := formatter.Format(aggr)

	w.Header().Set("Content-Disposition", "attachment; filename=sysinfo_report.txt")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(txt))
}

// sanitizeCSVCell guards against spreadsheet formula injection (DDE/CSV
// injection) when opening exported CSV files in Excel or LibreOffice.
func sanitizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func (s *Server) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	if !requireGET(w, r) {
		return
	}
	aggr := s.getAggrData()
	if aggr == nil {
		http.Error(w, "Данные ещё не готовы", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Disposition", "attachment; filename=sysinfo_processes.csv")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")

	// UTF-8 BOM ensures Windows Excel decodes Cyrillic names properly.
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})

	csvWriter := csv.NewWriter(w)
	_ = csvWriter.Write([]string{"PID", "Name", "CPU_Pct", "Mem_Pct", "User"})

	if proc, ok := aggr.Sections["processes"].(*processes.Info); ok {
		for _, p := range proc.Processes {
			_ = csvWriter.Write([]string{
				strconv.Itoa(int(p.PID)),
				sanitizeCSVCell(p.Name),
				fmt.Sprintf("%.1f", p.CPU),
				fmt.Sprintf("%.1f", p.Memory),
				sanitizeCSVCell(p.User),
			})
		}
	}
	csvWriter.Flush()
}

func (s *Server) handleExportHTML(w http.ResponseWriter, r *http.Request) {
	if !requireGET(w, r) {
		return
	}
	aggr := s.getAggrData()
	if aggr == nil {
		http.Error(w, "Данные ещё не готовы", http.StatusServiceUnavailable)
		return
	}

	content, err := GenerateHTMLBytes(aggr.Sections)
	if err != nil {
		http.Error(w, "Ошибка генерации HTML-отчёта", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Disposition", "attachment; filename=sysinfo_report.html")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(content)
}

// isLocalRequest checks if the HTTP request originates from loopback.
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

// validSameOrigin checks Fetch Metadata / Origin headers to block cross-site
// requests from malicious webpages targeting localhost.
func validSameOrigin(r *http.Request) bool {
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs != "same-origin" && sfs != "none" {
			return false
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

func (s *Server) handleProcessKill(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "Метод не поддерживается", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)

	// Security: restrict to loopback TCP + loopback Host (blocks DNS rebinding)
	// + same-origin metadata + per-session CSRF token header.
	if !isLocalRequest(r) || !isLoopbackHost(hostWithoutPort(r.Host)) {
		http.Error(w, "Завершение процессов доступно только с локальной машины", http.StatusForbidden)
		return
	}
	if !validSameOrigin(r) {
		http.Error(w, "Запрос отклонён политикой безопасности (Origin)", http.StatusForbidden)
		return
	}
	tok := r.Header.Get("X-SysInfoGo-CSRF")
	if len(tok) == 0 || subtle.ConstantTimeCompare([]byte(tok), []byte(s.csrfToken)) != 1 {
		http.Error(w, "Недействительный CSRF-токен", http.StatusForbidden)
		return
	}

	pidStr := r.URL.Query().Get("pid")
	if pidStr == "" {
		http.Error(w, "Не указан PID процесса", http.StatusBadRequest)
		return
	}
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 0 {
		http.Error(w, "Некорректный PID процесса", http.StatusBadRequest)
		return
	}
	if pid == os.Getpid() {
		http.Error(w, "Нельзя завершить сам процесс SysInfoGo", http.StatusForbidden)
		return
	}
	p, err := os.FindProcess(pid)
	if err == nil {
		err = p.Kill()
	}
	if err != nil {
		http.Error(w, "Не удалось завершить процесс (возможно, недостаточно прав или процесс уже завершён)", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

// isKnownDiskDevice validates that device matches an actual non-RAM disk
// currently discovered by SysInfoGo, preventing arbitrary /dev/* probing.
func (s *Server) isKnownDiskDevice(device string) bool {
	s.dataMutex.RLock()
	data := s.lastData
	s.dataMutex.RUnlock()
	if data == nil {
		return false
	}
	st, ok := data["storage"].(*storage.Info)
	if !ok || st == nil {
		return false
	}
	norm := strings.TrimPrefix(device, "/dev/")
	for _, d := range st.Disks {
		if d.IsRAMDisk || d.DeviceName == "" {
			continue
		}
		if d.DeviceName == device || strings.TrimPrefix(d.DeviceName, "/dev/") == norm {
			return true
		}
	}
	return false
}

func (s *Server) handleSmart(w http.ResponseWriter, r *http.Request) {
	if !requireGET(w, r) {
		return
	}
	device := r.URL.Query().Get("device")
	if device == "" {
		http.Error(w, "Не указано устройство (device)", http.StatusBadRequest)
		return
	}

	if len(device) > 128 || strings.Contains(device, "..") || !safeDeviceRegex.MatchString(device) {
		http.Error(w, "Некорректное имя устройства", http.StatusBadRequest)
		return
	}
	if !s.isKnownDiskDevice(device) {
		http.Error(w, "Устройство не найдено в списке обнаруженных накопителей", http.StatusNotFound)
		return
	}

	select {
	case s.smartSem <- struct{}{}:
		defer func() { <-s.smartSem }()
	default:
		http.Error(w, "Слишком много одновременных запросов SMART, повторите позже", http.StatusTooManyRequests)
		return
	}

	report := storage.GetSmartReportForDevice(r.Context(), device)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(report))
}

// handleDiagnostic runs the full sensor/permission scan, serialised and
// throttled so concurrent callers cannot stack heavy WMI/smartctl scans.
func (s *Server) handleDiagnostic(w http.ResponseWriter, r *http.Request) {
	if !requireGET(w, r) {
		return
	}
	s.diagMu.Lock()
	if s.diagInFlight || time.Since(s.lastDiag) < 3*time.Second {
		s.diagMu.Unlock()
		http.Error(w, "Диагностика уже выполняется или запускалась недавно — повторите через пару секунд", http.StatusTooManyRequests)
		return
	}
	s.diagInFlight = true
	s.diagMu.Unlock()

	defer func() {
		s.diagMu.Lock()
		s.diagInFlight = false
		s.lastDiag = time.Now()
		s.diagMu.Unlock()
	}()

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(diagnostic.Run(r.Context()))
}

// handlePower returns the OS power/sleep/crash journal report (default 7 days,
// bounded 1..90 days) for the Web Dashboard modal.
func (s *Server) handlePower(w http.ResponseWriter, r *http.Request) {
	if !requireGET(w, r) {
		return
	}
	days := 7
	if raw := r.URL.Query().Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 90 {
			http.Error(w, "Параметр days должен быть целым числом от 1 до 90", http.StatusBadRequest)
			return
		}
		days = n
	}

	s.powerMu.Lock()
	if s.powerInFlight || time.Since(s.lastPower) < 2*time.Second {
		s.powerMu.Unlock()
		http.Error(w, "Сбор журнала питания уже выполняется — повторите через пару секунд", http.StatusTooManyRequests)
		return
	}
	s.powerInFlight = true
	s.powerMu.Unlock()

	defer func() {
		s.powerMu.Lock()
		s.powerInFlight = false
		s.lastPower = time.Now()
		s.powerMu.Unlock()
	}()

	to := time.Now()
	from := to.AddDate(0, 0, -days)
	rep, err := power.Collect(r.Context(), from, to)
	if err != nil {
		http.Error(w, "Не удалось собрать отчёт по питанию и сбоям", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(rep)
}

// GenerateHTMLBytes creates a standalone offline HTML report in memory with
// embedded CSS, JS, snapshot JSON, and active locale dictionary.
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

	// Strip transient session-only secrets before embedding into an exported file.
	clean := make(map[string]any, len(data)+1)
	for k, v := range data {
		if k == "csrf_token" || k == "can_kill" {
			continue
		}
		clean[k] = v
	}
	if _, ok := clean["timestamp"]; !ok {
		clean["timestamp"] = time.Now().Format("2006-01-02 15:04:05")
	}

	jsonData, err := json.Marshal(clean)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal data: %w", err)
	}

	localeData, err := json.Marshal(locale.GetDictionary())
	if err != nil {
		localeData = []byte("{}")
	}

	htmlContent := string(indexBytes)
	htmlContent = strings.Replace(htmlContent,
		`<link rel="stylesheet" href="style.css">`,
		fmt.Sprintf("<style>\n%s\n</style>", cssBytes), 1)
	htmlContent = strings.Replace(htmlContent,
		`<script src="app.js"></script>`,
		fmt.Sprintf("<script>\n%s\n</script>", jsBytes), 1)
	htmlContent = strings.Replace(htmlContent,
		`<script id="injected-locale" type="application/json"></script>`,
		fmt.Sprintf(`<script id="injected-locale" type="application/json">%s</script>`, localeData), 1)
	htmlContent = strings.Replace(htmlContent,
		`<script id="injected-data" type="application/json"></script>`,
		fmt.Sprintf(`<script id="injected-data" type="application/json">%s</script>`, jsonData), 1)

	return []byte(htmlContent), nil
}
