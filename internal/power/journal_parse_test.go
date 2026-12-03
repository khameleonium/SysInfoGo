package power

import (
	"testing"
	"time"
)

func TestParseJournalLineStringFields(t *testing.T) {
	line := []byte(`{"__REALTIME_TIMESTAMP":"1767254400000000","_TRANSPORT":"kernel","MESSAGE":"Kernel panic - not syncing: VFS"}`)
	rec, err := parseJournalLine(line)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec.Transport != "kernel" {
		t.Errorf("Transport = %q", rec.Transport)
	}
	if rec.Message != "Kernel panic - not syncing: VFS" {
		t.Errorf("Message = %q", rec.Message)
	}
	want := time.UnixMicro(1767254400000000).UTC()
	if !rec.Timestamp().Equal(want) {
		t.Errorf("Timestamp = %v, want %v", rec.Timestamp(), want)
	}
}

func TestParseJournalLineByteArrayMessage(t *testing.T) {
	// journald emits non-UTF-8 fields as a JSON array of byte values instead
	// of a string. "ab" == [97, 98].
	line := []byte(`{"__REALTIME_TIMESTAMP":"1767254400000000","_TRANSPORT":"kernel","MESSAGE":[75,101,114,110,101,108,32,112,97,110,105,99]}`)
	rec, err := parseJournalLine(line)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec.Message != "Kernel panic" {
		t.Errorf("Message = %q, want %q (decoded from byte array)", rec.Message, "Kernel panic")
	}
}

func TestClassifyKernelMessage(t *testing.T) {
	cases := []struct {
		name    string
		message string
		want    EventType
	}{
		{"panic", "Kernel panic - not syncing: VFS: Unable to mount root fs", EventCrash},
		{"oops", "Oops: 0000 [#1] SMP PTI", EventCrash},
		{"suspend enter", "PM: suspend entry (deep)", EventSleepEnter},
		{"suspend exit", "PM: suspend exit", EventSleepExit},
		{"mce", "mce: [Hardware Error]: Machine Check Exception: 0", EventDriverOrHardwareFault},
		{"edac", "EDAC MC0: 1 CE memory read error", EventDriverOrHardwareFault},
		{"amdgpu hang", "amdgpu 0000:0a:00.0: [drm] GPU hang", EventDriverOrHardwareFault},
		{"i915 reset", "i915 0000:00:02.0: [drm] GPU reset", EventDriverOrHardwareFault},
		{"nvidia xid", "NVRM: Xid (PCI:0000:01:00): 79, pid=1234", EventDriverOrHardwareFault},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, ok := classifyKernelMessage(c.message)
			if !ok {
				t.Fatalf("expected message to be classified")
			}
			if got != c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestClassifyKernelMessageIgnoresUnrelated(t *testing.T) {
	benign := []string{
		"usb 1-1: new high-speed USB device number 2",
		"EDAC MC: Ver: 3.0.0",
		"EDAC amd64: F19h_M61h detected",
		"some subsystem mentioning XidString without NVRM",
	}
	for _, msg := range benign {
		if typ, _, ok := classifyKernelMessage(msg); ok {
			t.Errorf("expected benign kernel line %q to be unclassified, got %v", msg, typ)
		}
	}
}

func TestExtractOopsCode(t *testing.T) {
	if got := extractOopsCode("Oops: 0000 [#1] SMP PTI"); got != "0000" {
		t.Errorf("got %q, want %q", got, "0000")
	}
	if got := extractOopsCode("no marker here"); got != "" {
		t.Errorf("got %q, want empty when there's no Oops: marker", got)
	}
}

func TestParseKernelJournalLine(t *testing.T) {
	line := []byte(`{"__REALTIME_TIMESTAMP":"1767254400000000","_TRANSPORT":"kernel","MESSAGE":"Kernel panic - not syncing"}`)
	ev, ok := parseKernelJournalLine(line)
	if !ok {
		t.Fatal("expected the panic line to be classified")
	}
	if ev.Type != EventCrash {
		t.Errorf("Type = %v, want EventCrash", ev.Type)
	}
	if ev.Source != "journald: kernel" {
		t.Errorf("Source = %q", ev.Source)
	}
}

func TestParseKernelJournalLineIgnoresNonKernelTransport(t *testing.T) {
	line := []byte(`{"__REALTIME_TIMESTAMP":"1767254400000000","_TRANSPORT":"syslog","MESSAGE":"Kernel panic mentioned in a log message, not actually kernel transport"}`)
	if _, ok := parseKernelJournalLine(line); ok {
		t.Error("expected a non-kernel-transport line to be skipped even if the text matches")
	}
}

func TestParseCoredumpJournalLine(t *testing.T) {
	line := []byte(`{"__REALTIME_TIMESTAMP":"1767254400000000","SYSLOG_IDENTIFIER":"systemd-coredump","MESSAGE":"Process 1234 (myapp) of user 1000 dumped core."}`)
	ev, ok := parseCoredumpJournalLine(line)
	if !ok {
		t.Fatal("expected a coredump line to be classified")
	}
	if ev.Type != EventAppCrash {
		t.Errorf("Type = %v, want EventAppCrash", ev.Type)
	}
}

func TestParseUnitFailedJournalLine(t *testing.T) {
	line := []byte(`{"__REALTIME_TIMESTAMP":"1767254400000000","SYSLOG_IDENTIFIER":"systemd","_SYSTEMD_UNIT":"myd.service","MESSAGE":"myd.service: Failed with result 'exit-code'."}`)
	ev, ok := parseUnitFailedJournalLine(line)
	if !ok {
		t.Fatal("expected a 'Failed with result' line to be classified")
	}
	if ev.Type != EventServiceFault {
		t.Errorf("Type = %v, want EventServiceFault", ev.Type)
	}
	if ev.Code != "myd.service" {
		t.Errorf("Code = %q, want the unit name", ev.Code)
	}
}

func TestParseUnitFailedJournalLineIgnoresOtherSystemdLines(t *testing.T) {
	line := []byte(`{"__REALTIME_TIMESTAMP":"1767254400000000","SYSLOG_IDENTIFIER":"systemd","MESSAGE":"Started My Daemon."}`)
	if _, ok := parseUnitFailedJournalLine(line); ok {
		t.Error("expected an unrelated systemd line to be skipped")
	}
}
