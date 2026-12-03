package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/user/sysinfogo/internal/storage"
)

func TestSafeDeviceRegex(t *testing.T) {
	valid := []string{
		"sda", "sdb1", "nvme0n1", "pd0", "pd12", "disk0",
		"/dev/sda", "/dev/nvme0n1", "/dev/disk0s1",
	}
	for _, d := range valid {
		if !safeDeviceRegex.MatchString(d) {
			t.Errorf("expected %q to be accepted", d)
		}
	}

	invalid := []string{
		"", "..", "../etc/passwd", "/dev/../root", "sda/../sdb",
		"/etc/passwd", "a b", "sda;reboot", "\\\\.\\PHYSICALDRIVE0",
		"/dev//sda", ".hidden", "-s",
	}
	for _, d := range invalid {
		if safeDeviceRegex.MatchString(d) {
			t.Errorf("expected %q to be rejected", d)
		}
	}
}

func TestSecurityHeadersAndDNSRebinding(t *testing.T) {
	srv := NewServer("127.0.0.1", "8080", false, nil)
	handler := srv.securityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// DNS rebinding attempt with external Host header must be rejected in local mode.
	reqBad := httptest.NewRequest(http.MethodGet, "http://evil.example:8080/api/info", nil)
	recBad := httptest.NewRecorder()
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("DNS rebinding Host got %d, want 403", recBad.Code)
	}

	// Legitimate localhost request gets CSP frame-ancestors, X-Frame-Options, and no-store.
	reqOK := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/info", nil)
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("localhost Host got %d, want 200", recOK.Code)
	}
	if !strings.Contains(recOK.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("missing frame-ancestors 'none' in CSP: %q", recOK.Header().Get("Content-Security-Policy"))
	}
	if recOK.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("missing X-Frame-Options: DENY")
	}
	if recOK.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("missing Cache-Control: no-store on /api/")
	}
}

func TestProcessKillSecurityGuards(t *testing.T) {
	srv := NewServer("127.0.0.1", "8080", false, nil)

	tests := []struct {
		name       string
		method     string
		url        string
		remoteAddr string
		host       string
		origin     string
		sfs        string
		csrf       string
		wantCode   int
	}{
		{"reject GET", http.MethodGet, "/api/process/terminate?pid=123", "127.0.0.1:1234", "127.0.0.1:8080", "", "", srv.csrfToken, http.StatusMethodNotAllowed},
		{"reject remote IP", http.MethodPost, "/api/process/terminate?pid=123", "192.168.1.50:1234", "127.0.0.1:8080", "", "", srv.csrfToken, http.StatusForbidden},
		{"reject missing CSRF", http.MethodPost, "/api/process/terminate?pid=123", "127.0.0.1:1234", "127.0.0.1:8080", "", "", "", http.StatusForbidden},
		{"reject cross-site Sec-Fetch-Site", http.MethodPost, "/api/process/terminate?pid=123", "127.0.0.1:1234", "127.0.0.1:8080", "", "cross-site", srv.csrfToken, http.StatusForbidden},
		{"reject mismatched Origin", http.MethodPost, "/api/process/terminate?pid=123", "127.0.0.1:1234", "127.0.0.1:8080", "http://evil.com", "same-origin", srv.csrfToken, http.StatusForbidden},
		{"reject negative pid", http.MethodPost, "/api/process/terminate?pid=-1", "127.0.0.1:1234", "127.0.0.1:8080", "http://127.0.0.1:8080", "same-origin", srv.csrfToken, http.StatusBadRequest},
		{"reject zero pid", http.MethodPost, "/api/process/terminate?pid=0", "127.0.0.1:1234", "127.0.0.1:8080", "http://127.0.0.1:8080", "same-origin", srv.csrfToken, http.StatusBadRequest},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://"+tc.host+tc.url, nil)
			req.RemoteAddr = tc.remoteAddr
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.sfs != "" {
				req.Header.Set("Sec-Fetch-Site", tc.sfs)
			}
			if tc.csrf != "" {
				req.Header.Set("X-SysInfoGo-CSRF", tc.csrf)
			}
			rec := httptest.NewRecorder()
			srv.handleProcessKill(rec, req)
			if rec.Code != tc.wantCode {
				t.Errorf("got status %d (%q), want %d", rec.Code, rec.Body.String(), tc.wantCode)
			}
		})
	}
}

func TestSmartAllowlistRejectsArbitraryDevices(t *testing.T) {
	srv := NewServer("127.0.0.1", "8080", false, nil)
	srv.lastData = map[string]any{
		"storage": &storage.Info{
			Disks: []storage.DiskInfo{{DeviceName: "/dev/nvme0n1", Model: "TestNVMe"}},
		},
	}

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/smart?device=/dev/mem", nil)
	rec := httptest.NewRecorder()
	srv.handleSmart(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("arbitrary /dev/mem got %d, want 404", rec.Code)
	}
}

func TestSanitizeCSVCell(t *testing.T) {
	if got := sanitizeCSVCell("=cmd|'/C calc'!A0"); got != "'=cmd|'/C calc'!A0" {
		t.Errorf("got %q", got)
	}
	if got := sanitizeCSVCell("normal_proc"); got != "normal_proc" {
		t.Errorf("got %q", got)
	}
}

func TestGenerateHTMLBytesStripsCSRFAndInjectsLocale(t *testing.T) {
	out, err := GenerateHTMLBytes(map[string]any{
		"csrf_token": "secret-session-token",
		"can_kill":   true,
	})
	if err != nil {
		t.Fatalf("GenerateHTMLBytes error: %v", err)
	}
	s := string(out)
	if strings.Contains(s, "secret-session-token") {
		t.Fatal("GenerateHTMLBytes leaked csrf_token into static HTML")
	}
	if !strings.Contains(s, `id="injected-locale"`) || !strings.Contains(s, `id="injected-data"`) {
		t.Fatal("GenerateHTMLBytes missing injected scripts")
	}
}
