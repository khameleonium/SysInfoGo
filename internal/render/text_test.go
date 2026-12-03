package render

import (
	"strings"
	"testing"
	"time"

	"github.com/user/sysinfogo/internal/battery"
	"github.com/user/sysinfogo/internal/diagnostic"
	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/power"
	"github.com/user/sysinfogo/internal/processes"
)

func TestTextFormatterNoColorEmitsZeroANSI(t *testing.T) {
	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)

	aggr := &output.AggregatedData{
		Timestamp:    now.Format(time.RFC3339),
		Hostname:     "test-host",
		OS:           "linux amd64",
		IsAdmin:      true,
		SectionOrder: []string{"battery", "processes"},
		Sections: map[string]any{
			"battery": &battery.Info{
				Present:   true,
				Status:    "заряжена",
				ChargePct: 100,
				HealthPct: 95,
			},
			"processes": &processes.Info{
				TotalCount: 1,
				Processes:  []processes.ProcessInfo{{PID: 42, Name: "demo", CPU: 1.5, Memory: 0.4, User: "root"}},
			},
		},
		Warnings: []output.Warning{{Section: "cpu", Message: "no sensor"}},
	}

	f := NewTextFormatter(false, true, "auto", true)
	out := f.Format(aggr)
	if strings.Contains(out, "\033[") {
		t.Fatalf("UseColor=false leaked ANSI codes in Format(): %q", out)
	}
	if strings.Contains(out, "::") {
		t.Errorf("Format() produced double colon '::': %s", out)
	}
	if !strings.Contains(out, "Здоровье:") {
		t.Errorf("expected battery HealthPct to be labeled 'Здоровье:', got:\n%s", out)
	}
	if !strings.Contains(out, "PID") || !strings.Contains(out, "CPU %") {
		t.Errorf("expected processes table header, got:\n%s", out)
	}

	diagOut := f.FormatDiagnostic(&diagnostic.DiagnosticResult{
		OS:        "linux",
		Kernel:    "6.8.0",
		Hostname:  "test-host",
		IsAdmin:   true,
		Timestamp: now,
		Reports: []diagnostic.ComponentReport{{
			ComponentName: "Test",
			Checks:        []diagnostic.CheckItem{{Name: "Check", Status: diagnostic.StatusFail, ErrorMessage: "boom"}},
		}},
	})
	if strings.Contains(diagOut, "\033[") {
		t.Fatalf("UseColor=false leaked ANSI codes in FormatDiagnostic(): %q", diagOut)
	}

	rep := power.BuildReport([]power.Event{
		{Timestamp: now, Type: power.EventBoot, Source: "src", Message: "line1\nline2"},
	}, now.Add(-time.Hour), now.Add(time.Hour), nil)
	powOut := f.FormatPower(rep, true)
	if strings.Contains(powOut, "\033[") {
		t.Fatalf("UseColor=false leaked ANSI codes in FormatPower(): %q", powOut)
	}
	if !strings.Contains(powOut, "line2") {
		t.Errorf("FormatPower(full=true) truncated multi-line message:\n%s", powOut)
	}
}

func TestTextFormatterNilSafe(t *testing.T) {
	f := NewTextFormatter(false, false, "auto", false)
	if f.Format(nil) != "" || f.FormatDiagnostic(nil) != "" || f.FormatPower(nil, false) != "" {
		t.Fatal("expected empty output for nil inputs")
	}
}
