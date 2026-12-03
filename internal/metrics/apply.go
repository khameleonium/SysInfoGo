package metrics

import (
	"strconv"
	"time"

	"github.com/user/sysinfogo/internal/network"
	"github.com/user/sysinfogo/internal/storage"
)

// ApplyNetwork fills SpeedRecvMbps / SpeedSentMbps on every interface from the
// byte-counter deltas since the previous call, and drops trackers for
// interfaces that have disappeared.
func ApplyNetwork(t *Tracker, info *network.Info, now time.Time) {
	if t == nil || info == nil {
		return
	}
	keep := make(map[string]struct{}, len(info.Interfaces)*2)
	for i := range info.Interfaces {
		name := info.Interfaces[i].Name
		rx, tx := "net:rx:"+name, "net:tx:"+name
		keep[rx] = struct{}{}
		keep[tx] = struct{}{}
		info.Interfaces[i].SpeedRecvMbps = t.Mbps(rx, info.Interfaces[i].BytesRecv, now)
		info.Interfaces[i].SpeedSentMbps = t.Mbps(tx, info.Interfaces[i].BytesSent, now)
	}
	t.ForgetPrefix("net:", keep)
}

// ApplyStorage fills ReadMBps / WriteMBps on every disk from the byte-counter
// deltas since the previous call, and drops trackers for removed disks.
func ApplyStorage(t *Tracker, info *storage.Info, now time.Time) {
	if t == nil || info == nil {
		return
	}
	keep := make(map[string]struct{}, len(info.Disks)*2)
	for i := range info.Disks {
		id := strconv.Itoa(info.Disks[i].DiskNumber) + "_" + info.Disks[i].Model
		rk, wk := "disk:r:"+id, "disk:w:"+id
		keep[rk] = struct{}{}
		keep[wk] = struct{}{}
		info.Disks[i].ReadMBps = t.MBps(rk, info.Disks[i].ReadBytes, now)
		info.Disks[i].WriteMBps = t.MBps(wk, info.Disks[i].WriteBytes, now)
	}
	t.ForgetPrefix("disk:", keep)
}
