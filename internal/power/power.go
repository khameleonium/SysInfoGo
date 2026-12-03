// Package power reports the machine's boot / shutdown / sleep / crash history
// by reading the operating system's own records — never guessed or invented.
//
// Every fact carries the raw source it came from (a registry value, a file, an
// Event Log record, a journald field, ...). When a source is unavailable or a
// category simply cannot be determined on the current OS, that is reported as
// an explicit warning or an absent field — never filled in with a plausible
// default. This mirrors the rest of SysInfoGo: if the tool doesn't know, it
// says so, because that usually means the OS itself doesn't know either.
//
// Platform dispatch follows the same convention as every other collector in
// this project (internal/cpu, internal/storage, ...): one collect(ctx, from, to)
// function per OS, selected at compile time via build-tagged files
// (power_windows.go / power_linux.go / power_darwin.go), not a runtime
// interface/factory.
package power

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/user/sysinfogo/internal/output"
)

// EventType is a normalised, OS-independent classification of a power/fault
// event. It is always derived from structured identifiers (a Windows EventID
// + Provider, or a journald MESSAGE_ID/SYSLOG_IDENTIFIER/PRIORITY) — never
// from localized human-readable text.
type EventType string

const (
	EventBoot                  EventType = "boot"                // cold start of the OS
	EventShutdownClean         EventType = "shutdown_clean"      // OS-initiated, expected
	EventShutdownUnexpected    EventType = "shutdown_unexpected" // crash / hang / power loss
	EventCrash                 EventType = "crash"               // BSOD / kernel panic
	EventSleepEnter            EventType = "sleep_enter"
	EventSleepExit             EventType = "sleep_exit" // wake — distinct from EventBoot
	EventDriverOrHardwareFault EventType = "driver_or_hardware_fault"
	EventServiceFault          EventType = "service_fault"
	EventAppCrash              EventType = "app_crash"
	EventAppHang               EventType = "app_hang"
)

// Event is one normalised record in the timeline.
type Event struct {
	Timestamp time.Time `json:"timestamp"`
	Type      EventType `json:"type"`
	// Source names where the fact came from, e.g. "Event Log: Microsoft-Windows-Kernel-Power",
	// "registry: ShutdownTime", "journald: MESSAGE_ID", "wtmp (last -x)".
	Source string `json:"source"`
	// Message is the OS-provided text, shown as-is. It is never translated or
	// rewritten, and classification never depends on its content (English
	// kernel/systemd token strings used as a last-resort Linux signal are the
	// one documented exception — see journal_parse.go).
	Message string `json:"message,omitempty"`
	// Code is a structured error code when one exists (Windows bugcheck STOP
	// code, a service exit code, a kernel oops signature). Left empty — never
	// guessed — when the source didn't provide one.
	Code    string `json:"code,omitempty"`
	EventID int    `json:"event_id,omitempty"` // Windows Event Log only
}

// SessionStart answers "how did the current session begin", which the caller
// is expected to compute with `to` close to time.Now().
type SessionStart struct {
	Timestamp    time.Time `json:"timestamp"`
	Type         EventType `json:"type"` // EventBoot or EventSleepExit
	Source       string    `json:"source"`
	NearbyErrors []Event   `json:"nearby_errors,omitempty"`
}

// Stats summarises event counts over [From, To).
type Stats struct {
	From                   time.Time `json:"from"`
	To                     time.Time `json:"to"`
	Boots                  int       `json:"boots"`
	CleanShutdowns         int       `json:"clean_shutdowns"`
	UnexpectedShutdowns    int       `json:"unexpected_shutdowns"`
	SleepEnters            int       `json:"sleep_enters"`
	SleepExits             int       `json:"sleep_exits"`
	Crashes                int       `json:"crashes"`
	DriverOrHardwareFaults int       `json:"driver_or_hardware_faults"`
	ServiceFaults          int       `json:"service_faults"`
	AppCrashes             int       `json:"app_crashes"`
	AppHangs               int       `json:"app_hangs"`
}

// Report is the full result of a Collect call.
type Report struct {
	Stats          Stats            `json:"stats"`
	Timeline       []Event          `json:"timeline"`
	CurrentSession *SessionStart    `json:"current_session,omitempty"`
	Warnings       []output.Warning `json:"warnings,omitempty"`
	// CoverageFrom is the timestamp of the oldest event actually found, so the
	// caller can tell a genuinely quiet period from a log that simply doesn't
	// go back that far (rotation, size/time limits).
	CoverageFrom *time.Time `json:"coverage_from,omitempty"`
	// RequestTruncated is true when CoverageFrom is later than the requested
	// From — the available log history is shorter than what was asked for.
	RequestTruncated bool `json:"request_truncated,omitempty"`
}

// Collect gathers the power/crash history for [from, to) using whatever
// sources the current OS and the process's privileges make available.
func Collect(ctx context.Context, from, to time.Time) (*Report, error) {
	return collect(ctx, from, to)
}

// nearbyWindow bounds how soon after a session start a fault must have
// happened to be considered "related to this boot/wake".
const nearbyWindow = 3 * time.Minute

// dedupeWindow collapses same-typed events reported by more than one raw
// source (e.g. registry ShutdownTime and Event Log 6006 for the same clean
// shutdown) into a single timeline entry instead of double-counting them.
const dedupeWindow = 2 * time.Second

// crashDedupeWindow is wider: a single real crash is routinely reported by
// two different providers a few seconds to under a minute apart — e.g.
// Windows logs Kernel-Power EventID 41 right at the next boot, then
// WER-SystemErrorReporting EventID 1001 once it finishes processing the
// minidump. Without this, one BSOD would be counted twice.
const crashDedupeWindow = 60 * time.Second

func windowFor(t EventType) time.Duration {
	switch t {
	case EventCrash, EventDriverOrHardwareFault:
		return crashDedupeWindow
	default:
		return dedupeWindow
	}
}

// BuildReport assembles a Report from a raw, possibly-overlapping event list
// gathered from one or more sources. All aggregation/timeline/session-start
// logic lives here, shared by every platform provider, so it is written and
// tested exactly once (see power_test.go).
func BuildReport(events []Event, from, to time.Time, warnings []output.Warning) *Report {
	allDeduped := dedupe(events)

	// Filter Stats and Timeline strictly to [from, to]. Events earlier than
	// `from` (e.g. kernel boot time on a host with >7d uptime, or unfiltered
	// wtmp entries) are still inspected to identify CurrentSession if no start
	// occurred inside [from, to], without polluting period counts.
	inRange := make([]Event, 0, len(allDeduped))
	var latestStartAll *Event
	for i := range allDeduped {
		e := &allDeduped[i]
		if e.Timestamp.IsZero() {
			continue
		}
		if !e.Timestamp.After(to) && (e.Type == EventBoot || e.Type == EventSleepExit) {
			latestStartAll = e
		}
		if e.Timestamp.Before(from) || e.Timestamp.After(to) {
			continue
		}
		inRange = append(inRange, *e)
	}

	r := &Report{
		Stats:    Stats{From: from, To: to},
		Timeline: inRange,
		Warnings: warnings,
	}

	if len(inRange) > 0 {
		t := inRange[0].Timestamp
		r.CoverageFrom = &t
		if t.After(from) {
			r.RequestTruncated = true
		}
	}

	var lastStart *Event
	for i := range inRange {
		e := &inRange[i]
		switch e.Type {
		case EventBoot:
			r.Stats.Boots++
			lastStart = e
		case EventSleepExit:
			r.Stats.SleepExits++
			lastStart = e
		case EventShutdownClean:
			r.Stats.CleanShutdowns++
		case EventShutdownUnexpected:
			r.Stats.UnexpectedShutdowns++
		case EventSleepEnter:
			r.Stats.SleepEnters++
		case EventCrash:
			r.Stats.Crashes++
		case EventDriverOrHardwareFault:
			r.Stats.DriverOrHardwareFaults++
		case EventServiceFault:
			r.Stats.ServiceFaults++
		case EventAppCrash:
			r.Stats.AppCrashes++
		case EventAppHang:
			r.Stats.AppHangs++
		}
	}

	if lastStart == nil {
		lastStart = latestStartAll
	}
	if lastStart != nil {
		cs := &SessionStart{Timestamp: lastStart.Timestamp, Type: lastStart.Type, Source: lastStart.Source}
		for _, e := range allDeduped {
			if e.Timestamp.Before(lastStart.Timestamp) {
				continue
			}
			if e.Timestamp.Sub(lastStart.Timestamp) > nearbyWindow {
				break
			}
			if isFaultType(e.Type) {
				cs.NearbyErrors = append(cs.NearbyErrors, e)
			}
		}
		r.CurrentSession = cs
	}

	return r
}

func isFaultType(t EventType) bool {
	switch t {
	case EventCrash, EventDriverOrHardwareFault, EventServiceFault, EventAppCrash, EventAppHang, EventShutdownUnexpected:
		return true
	}
	return false
}

// dedupe sorts events chronologically and merges same-typed records that fall
// within their type's window (see windowFor) of the previous kept event of
// that SAME type — not merely the previous event overall. This matters in
// practice: a real BSOD interleaves several different event types in the
// System log (the driver/PnP fault, the unexpected-shutdown record, the next
// boot) between the Kernel-Power crash record and the WER bugcheck record
// that corroborates it, so comparing only against the immediately preceding
// record (regardless of its type) would miss the match.
func dedupe(events []Event) []Event {
	sorted := make([]Event, len(events))
	copy(sorted, events)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Timestamp.Before(sorted[j].Timestamp) })

	out := sorted[:0:0]
	lastIdxByType := make(map[EventType]int, 8)
	for _, e := range sorted {
		if idx, ok := lastIdxByType[e.Type]; ok {
			last := &out[idx]
			if !e.Timestamp.After(last.Timestamp.Add(windowFor(e.Type))) {
				mergeInto(last, e)
				continue
			}
		}
		out = append(out, e)
		lastIdxByType[e.Type] = len(out) - 1
	}
	return out
}

// mergeInto enriches kept with non-empty fields from incoming without moving
// kept.Timestamp (preserving strict chronological order in Timeline) and
// without overwriting an existing Code or longer Message.
func mergeInto(kept *Event, incoming Event) {
	if len(incoming.Message) > len(kept.Message) {
		kept.Message = incoming.Message
	}
	if kept.Code == "" && incoming.Code != "" {
		kept.Code = incoming.Code
	}
	if kept.EventID == 0 && incoming.EventID != 0 {
		kept.EventID = incoming.EventID
	}
	if incoming.Source != "" && !sourceContains(kept.Source, incoming.Source) {
		if kept.Source == "" {
			kept.Source = incoming.Source
		} else {
			kept.Source = kept.Source + " + " + incoming.Source
		}
	}
}

func sourceContains(combined, part string) bool {
	for _, s := range strings.Split(combined, " + ") {
		if s == part {
			return true
		}
	}
	return false
}
