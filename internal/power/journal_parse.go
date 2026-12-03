package power

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// This file has no build tag: it only parses journalctl's JSON-lines output
// (one systemd-journal-fields object per line, see man systemd.journal-fields)
// and classifies by structured fields — testable on any OS with fixture
// lines, same rationale as eventlog_parse.go. Only power_linux.go (which
// invokes journalctl) is Linux-only.
//
// journald guarantees a small set of fields are always present as strings
// (the "trusted" journal fields like __REALTIME_TIMESTAMP, _BOOT_ID) and a
// larger set that come from the log message itself and MAY be emitted as a
// JSON array of byte values instead of a string when the field contains
// non-UTF-8 bytes. rawJSONString below handles both shapes.

// journalRecord is the subset of a journalctl -o json object we use.
type journalRecord struct {
	RealtimeTimestamp string // microseconds since epoch, as a decimal string
	BootID            string
	Transport         string // _TRANSPORT: kernel, syslog, journal, stdout, ...
	SyslogIdentifier  string
	Priority          string // 0=emerg .. 7=debug, as a decimal string
	MessageID         string
	Message           string
	Unit              string // _SYSTEMD_UNIT
}

// parseJournalLine parses one line of `journalctl --output=json`.
func parseJournalLine(line []byte) (journalRecord, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(line, &raw); err != nil {
		return journalRecord{}, err
	}
	return journalRecord{
		RealtimeTimestamp: rawJSONString(raw["__REALTIME_TIMESTAMP"]),
		BootID:            rawJSONString(raw["_BOOT_ID"]),
		Transport:         rawJSONString(raw["_TRANSPORT"]),
		SyslogIdentifier:  rawJSONString(raw["SYSLOG_IDENTIFIER"]),
		Priority:          rawJSONString(raw["PRIORITY"]),
		MessageID:         rawJSONString(raw["MESSAGE_ID"]),
		Message:           rawJSONString(raw["MESSAGE"]),
		Unit:              rawJSONString(raw["_SYSTEMD_UNIT"]),
	}, nil
}

// rawJSONString decodes a journald JSON field that is either a plain string
// or (when the underlying bytes are not valid UTF-8) a JSON array of small
// integers, per journalctl's own documented behaviour.
func rawJSONString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var bytes []byte
	if err := json.Unmarshal(raw, &bytes); err == nil {
		return string(bytes)
	}
	return ""
}

// Timestamp converts __REALTIME_TIMESTAMP (microseconds since the Unix
// epoch) to a time.Time. Returns the zero Time if the field is absent/malformed.
func (r journalRecord) Timestamp() time.Time {
	us, err := strconv.ParseInt(r.RealtimeTimestamp, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMicro(us).UTC()
}

// Fixed, locale-invariant English kernel log tokens. These come from the
// Linux kernel's own source (never translated) and from vendor GPU driver
// logging, not from user-facing/localizable strings — the spec explicitly
// sanctions this specific, narrow use as a last resort where no structured
// field exists.
const (
	tokenKernelPanic  = "Kernel panic"
	tokenKernelOops   = "Oops"
	tokenSuspendEnter = "PM: suspend entry"
	tokenSuspendExit  = "PM: suspend exit"
	tokenMCE          = "Machine Check Exception"
	tokenEDAC         = "EDAC"
	tokenGPUHang      = "GPU hang"
	tokenGPUReset     = "GPU reset"
	tokenNvidiaXid    = "NVRM: Xid"
)

// isEDACFault distinguishes actual EDAC hardware error lines (e.g.
// "EDAC MC0: 1 CE memory read error") from benign EDAC driver init messages
// logged on every clean boot ("EDAC MC: Ver: 3.0.0").
func isEDACFault(message string) bool {
	if !strings.Contains(message, tokenEDAC) {
		return false
	}
	lower := strings.ToLower(message)
	return strings.Contains(lower, "error") ||
		strings.Contains(lower, "fault") ||
		strings.Contains(lower, "fail") ||
		strings.Contains(message, " CE ") ||
		strings.Contains(message, " UE ")
}

// classifyKernelMessage classifies a _TRANSPORT=kernel journal line. ok=false
// means this line isn't one of the categories we track.
func classifyKernelMessage(message string) (t EventType, code string, ok bool) {
	switch {
	case strings.Contains(message, tokenKernelPanic):
		return EventCrash, extractOopsCode(message), true
	case strings.HasPrefix(strings.TrimSpace(message), tokenKernelOops) || strings.Contains(message, tokenKernelOops+":"):
		return EventCrash, extractOopsCode(message), true
	case strings.Contains(message, tokenSuspendEnter):
		return EventSleepEnter, "", true
	case strings.Contains(message, tokenSuspendExit):
		return EventSleepExit, "", true
	case strings.Contains(message, tokenMCE), isEDACFault(message):
		return EventDriverOrHardwareFault, "", true
	case strings.Contains(message, tokenGPUHang), strings.Contains(message, tokenGPUReset), strings.Contains(message, tokenNvidiaXid):
		return EventDriverOrHardwareFault, "", true
	}
	return "", "", false
}

// extractOopsCode pulls a kernel oops signature out of an Oops line when
// present, e.g. "Oops: 0000 [#1] SMP" -> "0000".
func extractOopsCode(message string) string {
	_, rest, found := strings.Cut(message, "Oops: ")
	if !found {
		return ""
	}
	end := strings.IndexAny(rest, " \n")
	if end < 0 {
		end = len(rest)
	}
	code := strings.TrimSpace(rest[:end])
	if code == "" {
		return ""
	}
	return code
}

// parseKernelJournalLine parses one _TRANSPORT=kernel journalctl JSON line
// into an Event, or reports ok=false if it isn't a category we track.
func parseKernelJournalLine(line []byte) (Event, bool) {
	rec, err := parseJournalLine(line)
	if err != nil || rec.Transport != "kernel" {
		return Event{}, false
	}
	typ, code, ok := classifyKernelMessage(rec.Message)
	if !ok {
		return Event{}, false
	}
	ts := rec.Timestamp()
	if ts.IsZero() {
		return Event{}, false
	}
	return Event{
		Timestamp: ts,
		Type:      typ,
		Source:    "journald: kernel",
		Message:   rec.Message,
		Code:      code,
	}, true
}

// parseCoredumpJournalLine parses a SYSLOG_IDENTIFIER=systemd-coredump line
// (emitted by systemd-coredump for a crashed process) into an app-crash Event.
func parseCoredumpJournalLine(line []byte) (Event, bool) {
	rec, err := parseJournalLine(line)
	if err != nil || rec.SyslogIdentifier != "systemd-coredump" {
		return Event{}, false
	}
	ts := rec.Timestamp()
	if ts.IsZero() {
		return Event{}, false
	}
	return Event{
		Timestamp: ts,
		Type:      EventAppCrash,
		Source:    "journald: systemd-coredump",
		Message:   rec.Message,
	}, true
}

// unitFailedMarker is systemd's own fixed English log phrasing for a unit
// exiting with a failure result ("<unit>.service: Failed with result
// '<result>'."), unconditionally emitted by systemd's C code — not a
// translatable user-facing string. We rely on it only because no journald
// field reliably identifies "this log line means a unit just failed" across
// systemd versions without risking a wrong guess at an internal message
// catalog ID; Source is labelled accordingly so the report doesn't overstate
// its certainty.
const unitFailedMarker = "Failed with result"

// parseUnitFailedJournalLine parses a SYSLOG_IDENTIFIER=systemd line that
// contains systemd's own "Failed with result" phrasing.
func parseUnitFailedJournalLine(line []byte) (Event, bool) {
	rec, err := parseJournalLine(line)
	if err != nil || rec.SyslogIdentifier != "systemd" || !strings.Contains(rec.Message, unitFailedMarker) {
		return Event{}, false
	}
	ts := rec.Timestamp()
	if ts.IsZero() {
		return Event{}, false
	}
	unit := rec.Unit
	if unit == "" {
		if idx := strings.Index(rec.Message, ":"); idx > 0 {
			unit = strings.TrimSpace(rec.Message[:idx])
		}
	}
	return Event{
		Timestamp: ts,
		Type:      EventServiceFault,
		Source:    "journald: systemd (эвристика по тексту 'Failed with result')",
		Message:   rec.Message,
		Code:      unit,
	}, true
}
