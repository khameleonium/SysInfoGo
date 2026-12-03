package storage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/disk"
	"github.com/user/sysinfogo/internal/output"
)

func collect(ctx context.Context) (*Info, []output.Warning, error) {
	var warns []output.Warning

	parts, err := disk.PartitionsWithContext(ctx, false)
	if err != nil {
		return nil, warns, fmt.Errorf("disk partitions: %w", err)
	}

	blkMap := make(map[string]*DiskInfo)

	for _, p := range parts {
		blockName := blockDeviceName(p.Device)
		if blockName == "" {
			continue
		}
		if !strings.HasPrefix(p.Device, "/dev/") {
			continue
		}

		if _, ok := blkMap[blockName]; !ok {
			d := readBlockDeviceInfo(blockName)
			blkMap[blockName] = d
		}

		d := blkMap[blockName]
		usage, err := disk.UsageWithContext(ctx, p.Mountpoint)
		if err != nil {
			continue
		}

		part := PartitionInfo{
			Name:       p.Device,
			MountPoint: p.Mountpoint,
			FSType:     p.Fstype,
			TotalGB:    float64(usage.Total) / (1024 * 1024 * 1024),
			FreeGB:     float64(usage.Free) / (1024 * 1024 * 1024),
			UsedPct:    usage.UsedPercent,
		}
		d.Partitions = append(d.Partitions, part)
	}

	for _, d := range blkMap {
		devName := d.DeviceName
		if devName == "" && len(d.Partitions) > 0 {
			devName = d.Partitions[0].Name
		}
		if devName != "" {
			smartWarns := collectSmartLinux(ctx, devName, d)
			warns = append(warns, smartWarns...)
		}
	}

	disks := make([]DiskInfo, 0, len(blkMap))
	for _, d := range blkMap {
		disks = append(disks, *d)
	}
	sort.Slice(disks, func(i, j int) bool {
		return disks[i].DeviceName < disks[j].DeviceName
	})

	return &Info{Disks: disks}, warns, nil
}

func blockDeviceName(device string) string {
	clean := cleanDiskDeviceName(device)
	base := filepath.Base(clean)
	if base == "" || base == "." || base == "/" {
		return ""
	}
	if strings.HasPrefix(base, "nvme") || strings.HasPrefix(base, "mmcblk") || strings.HasPrefix(base, "loop") {
		return base
	}
	name := strings.TrimRight(base, "0123456789")
	if len(name) < 3 {
		return ""
	}
	return name
}

func readBlockDeviceInfo(blockName string) *DiskInfo {
	sysPath := "/sys/block/" + blockName + "/device"
	d := &DiskInfo{
		DeviceName: "/dev/" + blockName,
		Interface:  detectLinuxInterface(blockName),
	}

	if model, err := os.ReadFile(sysPath + "/model"); err == nil {
		d.Model = strings.TrimSpace(string(model))
	}
	if serial, err := os.ReadFile(sysPath + "/serial"); err == nil {
		d.Serial = strings.TrimSpace(string(serial))
	}
	if rev, err := os.ReadFile(sysPath + "/rev"); err == nil {
		d.FirmwareRevision = strings.TrimSpace(string(rev))
	}

	rotPath := "/sys/block/" + blockName + "/queue/rotational"
	if rot, err := os.ReadFile(rotPath); err == nil {
		if strings.TrimSpace(string(rot)) == "0" {
			d.MediaType = "SSD"
		} else {
			d.MediaType = "HDD"
		}
	}

	sectorSizePath := "/sys/block/" + blockName + "/queue/hw_sector_size"
	if data, err := os.ReadFile(sectorSizePath); err == nil {
		fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &d.BytesPerSector)
	}

	numSectorsPath := "/sys/block/" + blockName + "/size"
	if data, err := os.ReadFile(numSectorsPath); err == nil {
		fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &d.TotalSectors)
	}

	// Linux sysfs /sys/block/<dev>/size is ALWAYS expressed in 512-byte
	// sectors regardless of hw_sector_size (even on 4Kn drives).
	if d.TotalSectors > 0 {
		d.SizeGB = float64(d.TotalSectors) * 512 / (1024 * 1024 * 1024)
	}

	if d.Model == "" {
		d.Model = blockName
	}

	return d
}

// detectLinuxInterface classifies only device-name prefixes that are
// unambiguous. sd*/hd* are NOT mapped to SATA because USB, SAS and FireWire
// disks share the sd* prefix; that stays unknown ("").
func detectLinuxInterface(name string) string {
	upper := strings.ToUpper(name)
	switch {
	case strings.HasPrefix(upper, "NVME"):
		return "NVMe"
	case strings.HasPrefix(upper, "MMCBLK"):
		return "eMMC/SD"
	case strings.HasPrefix(upper, "VD"):
		return "virtio"
	case strings.HasPrefix(upper, "LOOP"):
		return "loop"
	default:
		return ""
	}
}

func collectSmartLinux(ctx context.Context, device string, d *DiskInfo) []output.Warning {
	smartCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	collectSmartCached(smartCtx, device, d)
	return nil
}
