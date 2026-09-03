package wmi

import (
	"context"
	"testing"
)

// TestQueryRecordsLive hits real WMI. Win32_OperatingSystem always exists and
// always has a non-empty Caption, so this fails loudly if the COM path ever
// regresses to returning rows with empty fields again.
func TestQueryRecordsLive(t *testing.T) {
	recs := QueryRecords(context.Background(), "Win32_OperatingSystem", "Caption,Version", "")
	if len(recs) == 0 {
		t.Fatal("Win32_OperatingSystem returned no records")
	}
	if recs[0]["Caption"] == "" {
		t.Errorf("Caption field not populated: %#v", recs[0])
	}
	if recs[0]["Version"] == "" {
		t.Errorf("Version field not populated: %#v", recs[0])
	}
}

// TestQueryRecordsNumericField guards the old bug where one numeric property
// (e.g. AdapterRAM / TotalVisibleMemorySize) aborted the whole result set.
func TestQueryRecordsNumericField(t *testing.T) {
	recs := QueryRecords(context.Background(), "Win32_OperatingSystem", "Caption,TotalVisibleMemorySize", "")
	if len(recs) == 0 {
		t.Fatal("query with a numeric field returned no records")
	}
	if recs[0]["TotalVisibleMemorySize"] == "" {
		t.Errorf("numeric field not populated: %#v", recs[0])
	}
}
