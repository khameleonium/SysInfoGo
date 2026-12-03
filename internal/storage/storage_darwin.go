package storage

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/disk"
	"github.com/user/sysinfogo/internal/output"
)

type macStorageVolume struct {
	disk       DiskInfo
	mountPoint string
	bsdName    string
}

func collect(ctx context.Context) (*Info, []output.Warning, error) {
	var warns []output.Warning

	parts, err := disk.PartitionsWithContext(ctx, false)
	if err != nil {
		return nil, warns, fmt.Errorf("disk partitions: %w", err)
	}

	usageByMount := make(map[string]PartitionInfo, len(parts))
	partByDev := make(map[string]PartitionInfo, len(parts))
	for _, p := range parts {
		if !strings.HasPrefix(p.Device, "/dev/") {
			continue
		}
		usage, uErr := disk.UsageWithContext(ctx, p.Mountpoint)
		if uErr != nil {
			continue
		}
		pi := PartitionInfo{
			Name:       p.Device,
			MountPoint: p.Mountpoint,
			FSType:     p.Fstype,
			TotalGB:    float64(usage.Total) / (1024 * 1024 * 1024),
			FreeGB:     float64(usage.Free) / (1024 * 1024 * 1024),
			UsedPct:    usage.UsedPercent,
		}
		usageByMount[p.Mountpoint] = pi
		partByDev[p.Device] = pi
	}

	volumes := queryMacPhysDisks(ctx)

	var disks []DiskInfo
	for _, vol := range volumes {
		d := vol.disk

		// Attach only the partition that actually belongs to this volume.
		if vol.mountPoint != "" {
			if pi, ok := usageByMount[vol.mountPoint]; ok {
				d.Partitions = append(d.Partitions, pi)
			}
		} else if vol.bsdName != "" {
			devPath := "/dev/" + strings.TrimPrefix(vol.bsdName, "/dev/")
			if pi, ok := partByDev[devPath]; ok {
				d.Partitions = append(d.Partitions, pi)
			}
		}

		if d.DeviceName == "" && vol.bsdName != "" {
			d.DeviceName = "/dev/" + strings.TrimPrefix(vol.bsdName, "/dev/")
		}
		if d.SizeGB == 0 && len(d.Partitions) > 0 {
			d.SizeGB = d.Partitions[0].TotalGB
		}

		target := d.DeviceName
		if target == "" && len(d.Partitions) > 0 {
			target = d.Partitions[0].Name
		}
		if target != "" {
			collectSmartDarwin(ctx, target, &d)
		}
		disks = append(disks, d)
	}

	if len(disks) == 0 {
		for _, p := range parts {
			pi, ok := usageByMount[p.Mountpoint]
			if !ok {
				continue
			}
			disks = append(disks, DiskInfo{
				DeviceName: p.Device,
				Model:      p.Device,
				SizeGB:     pi.TotalGB,
				Partitions: []PartitionInfo{pi},
			})
		}
	}

	return &Info{Disks: disks}, warns, nil
}

func leadingSpaces(s string) int {
	n := 0
	for _, r := range s {
		if r == ' ' {
			n++
		} else if r == '\t' {
			n += 4
		} else {
			break
		}
	}
	return n
}

func queryMacPhysDisks(ctx context.Context) []macStorageVolume {
	spCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	cmd := exec.CommandContext(spCtx, "system_profiler", "SPStorageDataType")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}

	var volumes []macStorageVolume
	var cur *macStorageVolume
	lines := strings.Split(string(out), "\n")

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "Storage:" {
			continue
		}

		// Measure indentation on the raw line BEFORE TrimSpace.
		// In SPStorageDataType, top-level volume headers sit at 4 spaces
		// ("    Macintosh HD:") while properties sit at 6+ spaces.
		indent := leadingSpaces(line)
		if indent <= 4 && strings.HasSuffix(trimmed, ":") {
			if cur != nil {
				volumes = append(volumes, *cur)
			}
			cur = &macStorageVolume{
				disk: DiskInfo{Model: strings.TrimSuffix(trimmed, ":")},
			}
			continue
		}

		if cur == nil {
			continue
		}

		switch {
		case strings.HasPrefix(trimmed, "Mount Point:"):
			cur.mountPoint = trimString(trimmed, "Mount Point:")
		case strings.HasPrefix(trimmed, "BSD Name:"):
			cur.bsdName = trimString(trimmed, "BSD Name:")
		case strings.HasPrefix(trimmed, "Capacity:") || strings.HasPrefix(trimmed, "Size:"):
			var sizeVal float64
			var unit string
			after := trimString(trimmed, ":")
			if _, err := fmt.Sscanf(after, "%f %s", &sizeVal, &unit); err == nil && sizeVal > 0 {
				switch strings.ToUpper(unit) {
				case "TB":
					cur.disk.SizeGB = sizeVal * 1024
				case "GB":
					cur.disk.SizeGB = sizeVal
				case "MB":
					cur.disk.SizeGB = sizeVal / 1024
				}
			}
		case strings.HasPrefix(trimmed, "Medium Type:"):
			mt := trimString(trimmed, "Medium Type:")
			upper := strings.ToUpper(mt)
			if strings.Contains(upper, "SOLID") || strings.Contains(upper, "SSD") {
				cur.disk.MediaType = "SSD"
			} else if strings.Contains(upper, "ROTATIONAL") || strings.Contains(upper, "HDD") {
				cur.disk.MediaType = "HDD"
			} else {
				cur.disk.MediaType = mt
			}
		case strings.HasPrefix(trimmed, "Protocol:"):
			cur.disk.Interface = trimString(trimmed, "Protocol:")
		case strings.HasPrefix(trimmed, "Device Name:"):
			if devModel := trimString(trimmed, "Device Name:"); devModel != "" {
				cur.disk.Model = devModel
			}
		case strings.HasPrefix(trimmed, "S.M.A.R.T. Status:"):
			smart := trimString(trimmed, "S.M.A.R.T. Status:")
			if smart != "" {
				cur.disk.Health = smart // verbatim OS verdict
			}
		}
	}

	if cur != nil {
		volumes = append(volumes, *cur)
	}

	return volumes
}

func trimString(s, prefix string) string {
	idx := strings.Index(s, prefix)
	if idx < 0 {
		return s
	}
	return strings.TrimSpace(s[idx+len(prefix):])
}

func collectSmartDarwin(ctx context.Context, device string, d *DiskInfo) []output.Warning {
	smartCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	collectSmartCached(smartCtx, device, d)
	return nil
}
