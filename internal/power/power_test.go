package power

import (
	"testing"
	"time"
)

func t0(mins int) time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(mins) * time.Minute)
}

func TestBuildReportCountsAndCoverage(t *testing.T) {
	events := []Event{
		{Timestamp: t0(0), Type: EventBoot, Source: "a"},
		{Timestamp: t0(10), Type: EventShutdownClean, Source: "a"},
		{Timestamp: t0(20), Type: EventBoot, Source: "a"},
		{Timestamp: t0(30), Type: EventCrash, Source: "a"},
	}
	from, to := t0(-100), t0(100)
	r := BuildReport(events, from, to, nil)

	if r.Stats.Boots != 2 {
		t.Errorf("Boots = %d, want 2", r.Stats.Boots)
	}
	if r.Stats.CleanShutdowns != 1 {
		t.Errorf("CleanShutdowns = %d, want 1", r.Stats.CleanShutdowns)
	}
	if r.Stats.Crashes != 1 {
		t.Errorf("Crashes = %d, want 1", r.Stats.Crashes)
	}
	if r.CoverageFrom == nil || !r.CoverageFrom.Equal(t0(0)) {
		t.Errorf("CoverageFrom = %v, want %v", r.CoverageFrom, t0(0))
	}
	if !r.RequestTruncated {
		t.Error("expected RequestTruncated=true: requested from is before the oldest event found")
	}
}

func TestBuildReportEmptyIsNotAnError(t *testing.T) {
	r := BuildReport(nil, t0(-10), t0(10), nil)
	if r.CoverageFrom != nil {
		t.Errorf("CoverageFrom = %v, want nil for no events", r.CoverageFrom)
	}
	if r.RequestTruncated {
		t.Error("RequestTruncated should be false when there is nothing to compare against")
	}
	if r.CurrentSession != nil {
		t.Error("CurrentSession should be nil when no boot/wake event exists")
	}
}

func TestBuildReportCurrentSessionAndNearbyErrors(t *testing.T) {
	events := []Event{
		{Timestamp: t0(0), Type: EventBoot, Source: "registry"},
		{Timestamp: t0(1), Type: EventDriverOrHardwareFault, Source: "eventlog", Message: "GPU TDR"},
		{Timestamp: t0(2), Type: EventServiceFault, Source: "eventlog"},
		{Timestamp: t0(30), Type: EventAppCrash, Source: "eventlog"}, // far outside the window
	}
	r := BuildReport(events, t0(-1), t0(5), nil)

	if r.CurrentSession == nil {
		t.Fatal("expected a CurrentSession")
	}
	if r.CurrentSession.Type != EventBoot {
		t.Errorf("CurrentSession.Type = %v, want EventBoot", r.CurrentSession.Type)
	}
	if len(r.CurrentSession.NearbyErrors) != 2 {
		t.Errorf("NearbyErrors = %d, want 2 (the app crash at +30m is outside the window)", len(r.CurrentSession.NearbyErrors))
	}
}

func TestBuildReportLatestStartWinsOverEarlierOne(t *testing.T) {
	events := []Event{
		{Timestamp: t0(0), Type: EventBoot, Source: "a"},
		{Timestamp: t0(10), Type: EventSleepEnter, Source: "a"},
		{Timestamp: t0(20), Type: EventSleepExit, Source: "a"},
	}
	r := BuildReport(events, t0(-1), t0(30), nil)
	if r.CurrentSession == nil || r.CurrentSession.Type != EventSleepExit {
		t.Fatalf("expected the most recent start to be the wake at t0(20), got %+v", r.CurrentSession)
	}
}

func TestDedupeMergesSameTypeWithinWindow(t *testing.T) {
	events := []Event{
		{Timestamp: t0(0), Type: EventShutdownClean, Source: "registry: ShutdownTime"},
		{Timestamp: t0(0).Add(500 * time.Millisecond), Type: EventShutdownClean, Source: "Event Log: EventLog", Message: "6006"},
	}
	r := BuildReport(events, t0(-1), t0(1), nil)

	if r.Stats.CleanShutdowns != 1 {
		t.Fatalf("CleanShutdowns = %d, want 1 (two sources describing the same shutdown must collapse into one)", r.Stats.CleanShutdowns)
	}
	got := r.Timeline[0]
	if got.Message != "6006" {
		t.Errorf("expected the richer (non-empty message) record to survive, got %+v", got)
	}
	if got.Source != "registry: ShutdownTime + Event Log: EventLog" {
		t.Errorf("expected merged Source to record both provenances, got %q", got.Source)
	}
}

func TestDedupeMergesCorroboratingCrashReportsAcrossAWiderWindow(t *testing.T) {
	// A real BSOD: Kernel-Power 41 detected at the next boot, WER 1001
	// reporting the bugcheck code ~7s later — two providers, one incident.
	events := []Event{
		{Timestamp: t0(0), Type: EventCrash, Source: "Event Log: Microsoft-Windows-Kernel-Power"},
		{Timestamp: t0(0).Add(7 * time.Second), Type: EventCrash, Source: "Event Log: Microsoft-Windows-WER-SystemErrorReporting", Code: "0x0000010e"},
	}
	r := BuildReport(events, t0(-1), t0(1), nil)
	if r.Stats.Crashes != 1 {
		t.Fatalf("Crashes = %d, want 1 (same BSOD reported by two providers)", r.Stats.Crashes)
	}
	if r.Timeline[0].Code != "0x0000010e" {
		t.Errorf("expected the merged record to keep the STOP code, got %+v", r.Timeline[0])
	}
}

func TestDedupeKeepsDistinctEventsApart(t *testing.T) {
	events := []Event{
		{Timestamp: t0(0), Type: EventBoot, Source: "a"},
		{Timestamp: t0(60), Type: EventBoot, Source: "a"}, // an hour later: a real second boot, not a duplicate
	}
	r := BuildReport(events, t0(-1), t0(120), nil)
	if r.Stats.Boots != 2 {
		t.Errorf("Boots = %d, want 2 (far apart in time, must not be merged)", r.Stats.Boots)
	}
}

func TestBuildReportFiltersOutOfRangeEvents(t *testing.T) {
	events := []Event{
		{Timestamp: t0(-500), Type: EventBoot, Source: "wtmp"},
		{Timestamp: t0(-400), Type: EventShutdownClean, Source: "wtmp"},
		{Timestamp: t0(10), Type: EventBoot, Source: "eventlog"},
		{Timestamp: t0(500), Type: EventCrash, Source: "future"},
	}
	r := BuildReport(events, t0(0), t0(100), nil)
	if r.Stats.Boots != 1 {
		t.Errorf("Boots = %d, want 1 (older wtmp boot must not be counted in range)", r.Stats.Boots)
	}
	if r.Stats.CleanShutdowns != 0 {
		t.Errorf("CleanShutdowns = %d, want 0", r.Stats.CleanShutdowns)
	}
	if r.Stats.Crashes != 0 {
		t.Errorf("Crashes = %d, want 0 (future event outside to)", r.Stats.Crashes)
	}
	if len(r.Timeline) != 1 {
		t.Errorf("Timeline len = %d, want 1", len(r.Timeline))
	}
}

func TestMergeIntoPreservesOrderAndFields(t *testing.T) {
	events := []Event{
		{Timestamp: t0(0), Type: EventCrash, Source: "srcA", Code: "0x0000010e", Message: "short"},
		{Timestamp: t0(0).Add(5 * time.Second), Type: EventBoot, Source: "boot"},
		{Timestamp: t0(0).Add(10 * time.Second), Type: EventCrash, Source: "srcB", Message: "much longer message without code"},
	}
	r := BuildReport(events, t0(-1), t0(5), nil)
	if len(r.Timeline) != 2 {
		t.Fatalf("Timeline len = %d, want 2", len(r.Timeline))
	}
	if !r.Timeline[0].Timestamp.Before(r.Timeline[1].Timestamp) {
		t.Fatalf("Timeline lost chronological order: %v then %v", r.Timeline[0].Timestamp, r.Timeline[1].Timestamp)
	}
	if r.Timeline[0].Code != "0x0000010e" {
		t.Errorf("Code was wiped on merge: got %q", r.Timeline[0].Code)
	}
	if r.Timeline[0].Message != "much longer message without code" {
		t.Errorf("Message was not enriched: got %q", r.Timeline[0].Message)
	}
}
