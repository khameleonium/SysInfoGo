package power

import (
	"encoding/xml"
	"errors"
	"regexp"
	"strings"
	"time"
)

// This file has no build tag: it only parses strings (the XML that
// EvtRender(EvtRenderEventXml) produces) and classifies by structured
// EventID+Provider+Channel. That makes it testable on any OS with fixed
// fixtures (see eventlog_parse_test.go), exactly as the spec asked for —
// "test providers without a real machine". Only evtapi_windows.go and
// power_windows.go (which call into these functions) are Windows-only.

// errNotRelevant marks an event this tool does not track (most of the System/
// Application log). It is not a parse failure.
var errNotRelevant = errors.New("power: event type not tracked")

// winEventXML mirrors the subset of the Windows Event Schema we need from
// EvtRender(EvtRenderEventXml, ...) output.
type winEventXML struct {
	System struct {
		Provider struct {
			Name string `xml:"Name,attr"`
		} `xml:"Provider"`
		EventID     int `xml:"EventID"`
		TimeCreated struct {
			SystemTime string `xml:"SystemTime,attr"`
		} `xml:"TimeCreated"`
		Channel string `xml:"Channel"`
	} `xml:"System"`
	EventData struct {
		Data []string `xml:"Data"`
	} `xml:"EventData"`
	UserData struct {
		InnerXML string `xml:",innerxml"`
	} `xml:"UserData"`
}

// serviceFaultEventIDs are the Service Control Manager EventIDs the spec
// lists as "a service/daemon failed to start or crashed".
var serviceFaultEventIDs = map[int]bool{
	7000: true, 7001: true, 7009: true, 7011: true, 7022: true,
	7023: true, 7024: true, 7026: true, 7031: true, 7034: true,
}

// classifyWindowsEvent maps a (Channel, Provider, EventID) triple to our
// normalised EventType, per the table in the spec. It never looks at message
// text. ok=false means this event is not one we track.
func classifyWindowsEvent(channel, provider string, eventID int) (t EventType, ok bool) {
	switch {
	case channel == "System" && provider == "EventLog" && eventID == 6005:
		return EventBoot, true
	case channel == "System" && provider == "EventLog" && eventID == 6006:
		return EventShutdownClean, true
	case channel == "System" && provider == "EventLog" && eventID == 6008:
		return EventShutdownUnexpected, true
	case channel == "System" && provider == "User32" && eventID == 1074:
		// User-initiated shutdown/restart: deliberate, not a fault.
		return EventShutdownClean, true
	case channel == "System" && provider == "Microsoft-Windows-Kernel-Power" && eventID == 41:
		return EventCrash, true
	case channel == "System" && provider == "Microsoft-Windows-Kernel-Power" && eventID == 42:
		return EventSleepEnter, true
	case channel == "System" && provider == "Microsoft-Windows-Power-Troubleshooter" && eventID == 1:
		return EventSleepExit, true
	case channel == "System" && provider == "Microsoft-Windows-WER-SystemErrorReporting" && eventID == 1001:
		return EventCrash, true
	case channel == "System" && provider == "Display" && eventID == 4101:
		return EventDriverOrHardwareFault, true
	case channel == "System" && provider == "Microsoft-Windows-WHEA-Logger":
		// WHEA uses many different EventIDs depending on the hardware error
		// type; the spec lists it as "EventID: разные" — match on provider alone.
		return EventDriverOrHardwareFault, true
	case channel == "System" && provider == "Microsoft-Windows-Kernel-PnP" && eventID == 219:
		return EventDriverOrHardwareFault, true
	case channel == "System" && provider == "Service Control Manager" && serviceFaultEventIDs[eventID]:
		return EventServiceFault, true
	case channel == "Application" && provider == "Application Error" && eventID == 1000:
		return EventAppCrash, true
	case channel == "Application" && provider == "Application Hang" && eventID == 1002:
		return EventAppHang, true
	}
	return "", false
}

// stopCodeRe matches a Windows bugcheck STOP code such as 0x0000010e inside
// the raw EventData of a WER-SystemErrorReporting 1001 event. If none is
// found, the caller leaves Code empty — it is never guessed.
var stopCodeRe = regexp.MustCompile(`0[xX][0-9A-Fa-f]{8}`)

func extractStopCode(s string) string {
	return stopCodeRe.FindString(s)
}

// parseWinEventXML parses one EvtRender(EvtRenderEventXml) document into an
// Event. It returns errNotRelevant for events we don't classify, so callers
// can skip them without treating that as a parse error.
func parseWinEventXML(raw string) (Event, error) {
	var v winEventXML
	if err := xml.Unmarshal([]byte(raw), &v); err != nil {
		return Event{}, err
	}

	typ, ok := classifyWindowsEvent(v.System.Channel, v.System.Provider.Name, v.System.EventID)
	if !ok {
		return Event{}, errNotRelevant
	}

	ts, err := time.Parse(time.RFC3339Nano, v.System.TimeCreated.SystemTime)
	if err != nil {
		return Event{}, err
	}

	var parts []string
	for _, d := range v.EventData.Data {
		if s := strings.TrimSpace(d); s != "" {
			parts = append(parts, s)
		}
	}
	message := strings.Join(parts, "; ")
	if message == "" && v.UserData.InnerXML != "" {
		message = strings.TrimSpace(v.UserData.InnerXML)
	}

	var code string
	if v.System.EventID == 1001 {
		code = extractStopCode(message)
	}

	return Event{
		Timestamp: ts,
		Type:      typ,
		Source:    "Event Log: " + v.System.Provider.Name,
		Message:   message,
		Code:      code,
		EventID:   v.System.EventID,
	}, nil
}
