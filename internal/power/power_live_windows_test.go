//go:build windows

package power

import (
	"context"
	"testing"
	"time"
)

// TestCollectLiveWindows exercises the real wevtapi.dll path end-to-end
// against this machine's actual Event Log, the way
// internal/wmi/wmi_live_windows_test.go guards the WMI/COM path. It doesn't
// assert on specific events (any real machine's log content varies) — it
// asserts that the plumbing itself works: the query succeeds, at least the
// registry/uptime baseline resolves, and no event we do decode comes back
// with a zero timestamp.
func TestCollectLiveWindows(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	report, err := Collect(ctx, time.Now().Add(-90*24*time.Hour), time.Now())
	if err != nil {
		t.Fatalf("Collect returned an error (should degrade, not fail): %v", err)
	}

	if report.CurrentSession == nil {
		t.Error("expected a CurrentSession (this process is running, so at least the uptime-counter boot fact must be present)")
	}
	for _, w := range report.Warnings {
		t.Logf("warning: %s (%s)", w.Message, w.OSHint)
	}
	for _, ev := range report.Timeline {
		if ev.Timestamp.IsZero() {
			t.Errorf("event has a zero timestamp: %+v", ev)
		}
		t.Logf("%s  %-24s  %-40s  %s", ev.Timestamp.Format(time.RFC3339), ev.Type, ev.Source, ev.Message)
	}
	t.Logf("stats: %+v", report.Stats)
}

func TestEvtQueryBuildsAndRunsAgainstRealLog(t *testing.T) {
	if !evtAvailable() {
		t.Skip("wevtapi.dll not available")
	}
	q, err := buildEventQueryXML(time.Now().Add(-24*time.Hour), time.Now())
	if err != nil {
		t.Fatalf("buildEventQueryXML: %v", err)
	}
	t.Logf("query:\n%s", q)

	h, err := evtQuery(q)
	if err != nil {
		t.Fatalf("evtQuery failed against the real System/Application logs: %v", err)
	}
	defer evtClose(h)

	batch, err := evtNext(h, 5)
	if err != nil {
		t.Fatalf("evtNext: %v", err)
	}
	t.Logf("got %d event handles in first batch (0 is fine if nothing matched in the last 24h)", len(batch))
	for _, eh := range batch {
		xmlDoc, err := evtRenderXML(eh)
		evtClose(eh)
		if err != nil {
			t.Errorf("evtRenderXML: %v", err)
			continue
		}
		if len(xmlDoc) == 0 {
			t.Error("evtRenderXML returned empty XML")
		}
	}
}
