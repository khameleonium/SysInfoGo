package power

import (
	"errors"
	"testing"
	"time"
)

// winEventFixture builds a minimal EvtRender(EvtRenderEventXml)-shaped
// document, close to what wevtapi.dll actually returns, for a given
// channel/provider/EventID/time and optional EventData values.
func winEventFixture(channel, provider string, eventID int, systemTime string, data ...string) string {
	x := `<Event xmlns="http://schemas.microsoft.com/win32/2004/08/events/event"><System>` +
		`<Provider Name="` + provider + `"/>` +
		`<EventID>` + itoa(eventID) + `</EventID>` +
		`<TimeCreated SystemTime="` + systemTime + `"/>` +
		`<Channel>` + channel + `</Channel>` +
		`</System><EventData>`
	for _, d := range data {
		x += "<Data>" + d + "</Data>"
	}
	x += `</EventData></Event>`
	return x
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

func TestClassifyWindowsEventTable(t *testing.T) {
	cases := []struct {
		name              string
		channel, provider string
		eventID           int
		want              EventType
	}{
		{"clean boot", "System", "EventLog", 6005, EventBoot},
		{"clean shutdown", "System", "EventLog", 6006, EventShutdownClean},
		{"unexpected shutdown", "System", "EventLog", 6008, EventShutdownUnexpected},
		{"user-initiated shutdown/reboot", "System", "User32", 1074, EventShutdownClean},
		{"kernel-power critical -> crash", "System", "Microsoft-Windows-Kernel-Power", 41, EventCrash},
		{"kernel-power sleep enter", "System", "Microsoft-Windows-Kernel-Power", 42, EventSleepEnter},
		{"power-troubleshooter wake", "System", "Microsoft-Windows-Power-Troubleshooter", 1, EventSleepExit},
		{"WER bugcheck", "System", "Microsoft-Windows-WER-SystemErrorReporting", 1001, EventCrash},
		{"display TDR", "System", "Display", 4101, EventDriverOrHardwareFault},
		{"WHEA any id", "System", "Microsoft-Windows-WHEA-Logger", 17, EventDriverOrHardwareFault},
		{"PnP device failed", "System", "Microsoft-Windows-Kernel-PnP", 219, EventDriverOrHardwareFault},
		{"service fault 7000", "System", "Service Control Manager", 7000, EventServiceFault},
		{"service fault 7034", "System", "Service Control Manager", 7034, EventServiceFault},
		{"app crash", "Application", "Application Error", 1000, EventAppCrash},
		{"app hang", "Application", "Application Hang", 1002, EventAppHang},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := classifyWindowsEvent(c.channel, c.provider, c.eventID)
			if !ok {
				t.Fatalf("expected event to be classified, got ok=false")
			}
			if got != c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestClassifyWindowsEventIgnoresUnrelatedEvents(t *testing.T) {
	unrelated := []struct {
		channel, provider string
		eventID           int
	}{
		{"System", "Service Control Manager", 7036}, // service state change, not a fault
		{"Application", "Some App", 999},
		{"Application", "MsiInstaller", 1000}, // EventID 1000 from non-Application Error provider
		{"Application", "ESENT", 1002},        // EventID 1002 from non-Application Hang provider
		{"Security", "Microsoft-Windows-Security-Auditing", 4624},
	}
	for _, u := range unrelated {
		if _, ok := classifyWindowsEvent(u.channel, u.provider, u.eventID); ok {
			t.Errorf("expected %+v to be unclassified (ok=false)", u)
		}
	}
}

func TestParseWinEventXMLBoot(t *testing.T) {
	xmlDoc := winEventFixture("System", "EventLog", 6005, "2026-09-01T08:15:23.1234567Z")
	ev, err := parseWinEventXML(xmlDoc)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ev.Type != EventBoot {
		t.Errorf("Type = %v, want EventBoot", ev.Type)
	}
	if ev.EventID != 6005 {
		t.Errorf("EventID = %d, want 6005", ev.EventID)
	}
	if ev.Source != "Event Log: EventLog" {
		t.Errorf("Source = %q", ev.Source)
	}
	wantTime := time.Date(2026, 9, 1, 8, 15, 23, 123456700, time.UTC)
	if !ev.Timestamp.Equal(wantTime) {
		t.Errorf("Timestamp = %v, want %v", ev.Timestamp, wantTime)
	}
}

func TestParseWinEventXMLExtractsStopCode(t *testing.T) {
	xmlDoc := winEventFixture("System", "Microsoft-Windows-WER-SystemErrorReporting", 1001,
		"2026-09-01T08:16:00.0000000Z",
		"BlueScreen", "0x0000010e (0xffffbb04a1cf6360, 0x0000000000000002, 0x0000000000000000, 0xfffff8054d7a4ba0)")
	ev, err := parseWinEventXML(xmlDoc)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ev.Type != EventCrash {
		t.Fatalf("Type = %v, want EventCrash", ev.Type)
	}
	if ev.Code != "0x0000010e" {
		t.Errorf("Code = %q, want 0x0000010e", ev.Code)
	}
}

func TestParseWinEventXMLNoStopCodeIsEmptyNotGuessed(t *testing.T) {
	xmlDoc := winEventFixture("System", "Microsoft-Windows-WER-SystemErrorReporting", 1001,
		"2026-09-01T08:16:00.0000000Z", "no hex code in here")
	ev, err := parseWinEventXML(xmlDoc)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ev.Code != "" {
		t.Errorf("Code = %q, want empty when no STOP code pattern is present", ev.Code)
	}
}

func TestParseWinEventXMLUnrelatedEventIsSkipped(t *testing.T) {
	xmlDoc := winEventFixture("Security", "Microsoft-Windows-Security-Auditing", 4624, "2026-09-01T08:16:00.0000000Z")
	_, err := parseWinEventXML(xmlDoc)
	if !errors.Is(err, errNotRelevant) {
		t.Errorf("err = %v, want errNotRelevant", err)
	}
}
