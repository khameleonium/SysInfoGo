package wmi

import (
	"context"
	"testing"
)

func TestSplitFields(t *testing.T) {
	got := splitFields("A, B ,C")
	want := []string{"A", "B", "C"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("field %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestQueryRecordsCaching(t *testing.T) {
	// Win32_ComputerSystem is static, so a second call must hit the cache and
	// return the identical slice header.
	a := QueryRecords(context.Background(), "Win32_ComputerSystem", "Name", "")
	b := QueryRecords(context.Background(), "Win32_ComputerSystem", "Name", "")
	if len(a) == 0 {
		t.Skip("Win32_ComputerSystem unavailable")
	}
	if &a[0] != &b[0] {
		t.Error("expected cached result to be reused")
	}
}

func TestQueryRecordsUnknownClass(t *testing.T) {
	if got := QueryRecords(context.Background(), "Win32_NoSuchClass_xyz", "Name", ""); got != nil {
		t.Errorf("unknown class: got %v, want nil", got)
	}
}
