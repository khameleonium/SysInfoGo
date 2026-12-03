package metrics

import (
	"math"
	"testing"
	"time"

	"github.com/user/sysinfogo/internal/network"
	"github.com/user/sysinfogo/internal/storage"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestTrackerFirstSampleIsZero(t *testing.T) {
	tr := NewTracker()
	if got := tr.Mbps("x", 1000, time.Unix(0, 0)); got != 0 {
		t.Fatalf("first sample: got %v, want 0", got)
	}
}

func TestTrackerMbps(t *testing.T) {
	tr := NewTracker()
	t0 := time.Unix(0, 0)
	tr.Mbps("eth0", 0, t0)
	// 1_000_000 bytes over 1s = 8 Mbit / 1s = 8 Mbps
	got := tr.Mbps("eth0", 1_000_000, t0.Add(time.Second))
	if !approx(got, 8) {
		t.Fatalf("Mbps: got %v, want 8", got)
	}
}

func TestTrackerMBps(t *testing.T) {
	tr := NewTracker()
	t0 := time.Unix(0, 0)
	tr.MBps("disk", 0, t0)
	// 5_000_000 bytes over 2s = 2.5 MB/s
	got := tr.MBps("disk", 5_000_000, t0.Add(2*time.Second))
	if !approx(got, 2.5) {
		t.Fatalf("MBps: got %v, want 2.5", got)
	}
}

func TestTrackerCounterResetYieldsZero(t *testing.T) {
	tr := NewTracker()
	t0 := time.Unix(0, 0)
	tr.Mbps("if", 1_000_000, t0)
	if got := tr.Mbps("if", 10, t0.Add(time.Second)); got != 0 {
		t.Fatalf("counter reset: got %v, want 0", got)
	}
}

func TestTrackerForget(t *testing.T) {
	tr := NewTracker()
	now := time.Unix(0, 0)
	tr.Mbps("a", 1, now)
	tr.Mbps("b", 1, now)
	tr.Forget(map[string]struct{}{"a": {}})
	// "b" was dropped, so its next sample is treated as first -> 0
	if got := tr.Mbps("b", 1_000_000, now.Add(time.Second)); got != 0 {
		t.Fatalf("forgotten key: got %v, want 0", got)
	}
	// "a" retained
	if got := tr.Mbps("a", 1_000_001, now.Add(time.Second)); got == 0 {
		t.Fatal("retained key should produce a non-zero rate")
	}
}

func TestApplyNetworkDoesNotWipeStorageTracker(t *testing.T) {
	tr := NewTracker()
	t0 := time.Unix(100, 0)

	net1 := &network.Info{Interfaces: []network.InterfaceInfo{{Name: "eth0", BytesRecv: 1000, BytesSent: 500}}}
	st1 := &storage.Info{Disks: []storage.DiskInfo{{DiskNumber: 0, Model: "NVMe0", ReadBytes: 1_000_000, WriteBytes: 2_000_000}}}

	ApplyNetwork(tr, net1, t0)
	ApplyStorage(tr, st1, t0)

	t1 := t0.Add(time.Second)
	net2 := &network.Info{Interfaces: []network.InterfaceInfo{{Name: "eth0", BytesRecv: 1_001_000, BytesSent: 500}}}
	st2 := &storage.Info{Disks: []storage.DiskInfo{{DiskNumber: 0, Model: "NVMe0", ReadBytes: 6_000_000, WriteBytes: 4_000_000}}}

	ApplyNetwork(tr, net2, t1)
	ApplyStorage(tr, st2, t1)

	if !approx(st2.Disks[0].ReadMBps, 5.0) {
		t.Fatalf("ReadMBps = %v, want 5.0 (ApplyNetwork must not wipe disk tracker keys)", st2.Disks[0].ReadMBps)
	}
	if !approx(st2.Disks[0].WriteMBps, 2.0) {
		t.Fatalf("WriteMBps = %v, want 2.0", st2.Disks[0].WriteMBps)
	}
	if !approx(net2.Interfaces[0].SpeedRecvMbps, 8.0) {
		t.Fatalf("SpeedRecvMbps = %v, want 8.0", net2.Interfaces[0].SpeedRecvMbps)
	}
}
