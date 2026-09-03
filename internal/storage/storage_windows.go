package storage

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/disk"
	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/wmi"
)

type wmiPartition struct {
	DiskIndex   int
	PartIndex   int
	Name        string
	SizeBytes   uint64
	Type        string
	Description string
}

// partKey is the "<diskIndex>,<partIndex>" key shared by the partition list and
// the WMI association maps. It avoids Win32_DiskPartition.Name, which COM
// returns localised ("Диск #1, раздел #1") while the association __PATH strings
// stay invariant ("Disk #1, Partition #1").
func partKey(diskIdx, partIdx int) string {
	return fmt.Sprintf("%d,%d", diskIdx, partIdx)
}

type wmiDisk struct {
	Index         int
	Model         string
	Serial        string
	MediaType     string // raw Win32_DiskDrive.MediaType ("Fixed hard disk media"...)
	Size          uint64
	InterfaceType string // raw Win32_DiskDrive.InterfaceType ("IDE", "SCSI", "USB")
	Firmware      string
	BytesPerSec   int
	TotalSectors  uint64
	PNPID         string
	Status        string // Win32_DiskDrive.Status — the OS's own verdict

	// From MSFT_PhysicalDisk (Storage namespace), when available.
	MSFTMediaCode int // 0 unknown, 3 HDD, 4 SSD, 5 SCM
	MSFTBusType   int // see busTypeName
	SpindleRPM    int // 0 for SSD
}

type wmiStaticCache struct {
	disks           []wmiDisk
	partitions      []wmiPartition
	driveToDisk     map[string]int
	partRefToLetter map[string]string
	timestamp       time.Time
	sync.Mutex
}

var cache wmiStaticCache

func getWMIData(ctx context.Context) ([]wmiDisk, []wmiPartition, map[string]int, map[string]string) {
	cache.Lock()
	defer cache.Unlock()

	if time.Since(cache.timestamp) < 30*time.Second && cache.disks != nil {
		return cache.disks, cache.partitions, cache.driveToDisk, cache.partRefToLetter
	}

	cache.disks = queryWMIDisks(ctx)
	cache.partitions = queryWMIPartitions(ctx)
	cache.driveToDisk, cache.partRefToLetter = buildDriveToDiskMap(ctx)
	cache.timestamp = time.Now()

	return cache.disks, cache.partitions, cache.driveToDisk, cache.partRefToLetter
}

func collect(ctx context.Context) (*Info, []output.Warning, error) {
	var warns []output.Warning

	wmiDisks, wmiPartitions, driveToDisk, partRefToLetter := getWMIData(ctx)

	parts, _ := disk.PartitionsWithContext(ctx, false)

	partitionByDisk := make(map[int][]wmiPartition)
	for _, wp := range wmiPartitions {
		partitionByDisk[wp.DiskIndex] = append(partitionByDisk[wp.DiskIndex], wp)
	}

	usageByLetter := make(map[string]*disk.UsageStat)
	for _, p := range parts {
		letter := strings.TrimRight(strings.TrimRight(p.Mountpoint, `\`), `:`)
		if u, err := disk.UsageWithContext(ctx, p.Mountpoint); err == nil {
			uCopy := *u
			usageByLetter[letter] = &uCopy
		}
	}

	var disks []DiskInfo
	seenDisks := make(map[int]int)

	for _, p := range parts {
		letter := strings.TrimRight(strings.TrimRight(p.Mountpoint, `\`), `:`)
		diskNum, ok := driveToDisk[letter]
		if !ok {
			continue
		}

		idx, ok2 := seenDisks[diskNum]
		if !ok2 {
			phys := findWMIByDiskNumber(wmiDisks, diskNum)

			if wmParts, ok := partitionByDisk[diskNum]; ok {
				for _, wp := range wmParts {
					if letter := partRefToLetter[partKey(wp.DiskIndex, wp.PartIndex)]; letter != "" {
						continue
					}
					phys.Partitions = append(phys.Partitions, hiddenPartition(wp))
				}
			}

			disks = append(disks, phys)
			idx = len(disks) - 1
			seenDisks[diskNum] = idx
		}

		u := usageByLetter[letter]
		if u == nil {
			continue
		}

		part := PartitionInfo{
			Name:       p.Device,
			MountPoint: strings.TrimRight(p.Mountpoint, `\`),
			FSType:     p.Fstype,
			TotalGB:    float64(u.Total) / (1024 * 1024 * 1024),
			FreeGB:     float64(u.Free) / (1024 * 1024 * 1024),
			UsedPct:    u.UsedPercent,
		}

		if wmParts, ok := partitionByDisk[diskNum]; ok {
			for _, wp := range wmParts {
				if strings.EqualFold(partRefToLetter[partKey(wp.DiskIndex, wp.PartIndex)], letter) {
					part.Type = wpDescription(wp)
					break
				}
			}
		}

		disks[idx].Partitions = append(disks[idx].Partitions, part)
	}

	for _, wd := range wmiDisks {
		if _, seen := seenDisks[wd.Index]; seen {
			continue
		}
		d := wmiDiskToInfo(wd)
		if wmParts, ok := partitionByDisk[wd.Index]; ok {
			for _, wp := range wmParts {
				if letter := partRefToLetter[partKey(wp.DiskIndex, wp.PartIndex)]; letter != "" {
					continue
				}
				d.Partitions = append(d.Partitions, hiddenPartition(wp))
			}
		}
		disks = append(disks, d)
	}

	for _, rd := range detectRAMDisks(ctx, usageByLetter, driveToDisk) {
		disks = append(disks, DiskInfo{
			Model:     fmt.Sprintf("RAM-диск (%s:)", rd.Name),
			Interface: "RAM Disk",
			MediaType: "RAM",
			IsRAMDisk: true,
			SizeGB:    float64(rd.Total) / (1024 * 1024 * 1024),
			Partitions: []PartitionInfo{{
				Name:       fmt.Sprintf("%s:", rd.Name),
				MountPoint: fmt.Sprintf("%s:", rd.Name),
				FSType:     rd.FSType,
				TotalGB:    float64(rd.Total) / (1024 * 1024 * 1024),
				FreeGB:     float64(rd.Free) / (1024 * 1024 * 1024),
				UsedPct:    percent(rd.Total-rd.Free, rd.Total),
			}},
		})
	}

	for i := range disks {
		if !disks[i].IsRAMDisk {
			warns = append(warns, collectSmartWindows(ctx, &disks[i])...)
		}
	}

	return &Info{Disks: disks}, warns, nil
}

func percent(part, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) / float64(total) * 100
}

func hiddenPartition(wp wmiPartition) PartitionInfo {
	return PartitionInfo{
		Name:    wp.Name,
		FSType:  classifyPartType(wp.Type),
		TotalGB: float64(wp.SizeBytes) / (1024 * 1024 * 1024),
		Type:    wpDescription(wp),
		Hidden:  true,
	}
}

type ramDisk struct {
	Name, FSType string
	Total, Free  uint64
}

func detectRAMDisks(ctx context.Context, usageByLetter map[string]*disk.UsageStat, driveToDisk map[string]int) []ramDisk {
	var result []ramDisk

	for _, rec := range wmi.QueryRecordsLive(ctx, "Win32_LogicalDisk",
		"DeviceID,Description,FileSystem,Size,VolumeName,FreeSpace", "") {
		letter := strings.TrimSuffix(strings.TrimSpace(rec["DeviceID"]), ":")
		if !strings.Contains(strings.ToUpper(rec["Description"]+" "+rec["VolumeName"]), "RAM") {
			continue
		}
		if _, mapped := driveToDisk[letter]; mapped {
			continue
		}
		result = append(result, ramDisk{
			Name:   letter,
			FSType: rec["FileSystem"],
			Total:  parseUint(rec["Size"]),
			Free:   parseUint(rec["FreeSpace"]),
		})
		delete(usageByLetter, letter)
	}
	return result
}

func wmiDiskToInfo(wd wmiDisk) DiskInfo {
	d := DiskInfo{
		DiskNumber:       wd.Index,
		DeviceName:       fmt.Sprintf("pd%d", wd.Index),
		Model:            wd.Model,
		Serial:           wd.Serial,
		MediaType:        mediaType(wd),
		Interface:        interfaceName(wd),
		FirmwareRevision: wd.Firmware,
		BytesPerSector:   wd.BytesPerSec,
		TotalSectors:     wd.TotalSectors,
		RPM:              wd.SpindleRPM,
		PNPID:            wd.PNPID,
		Health:           wd.Status, // OS verdict, verbatim
	}
	if wd.Size > 0 {
		d.SizeGB = float64(wd.Size) / (1024 * 1024 * 1024)
	}
	return d
}

func findWMIByDiskNumber(disks []wmiDisk, num int) DiskInfo {
	for _, wd := range disks {
		if wd.Index == num {
			return wmiDiskToInfo(wd)
		}
	}
	return DiskInfo{DiskNumber: num, DeviceName: fmt.Sprintf("pd%d", num)}
}

// mediaType prefers the MSFT_PhysicalDisk numeric code (authoritative); it only
// falls back to string sniffing for unambiguous cases and otherwise returns ""
// rather than guessing HDD.
func mediaType(wd wmiDisk) string {
	switch wd.MSFTMediaCode {
	case 3:
		return "HDD"
	case 4:
		return "SSD"
	case 5:
		return "SCM"
	}
	upper := strings.ToUpper(wd.MediaType + " " + wd.InterfaceType + " " + wd.Model)
	switch {
	case strings.Contains(upper, "SSD"), strings.Contains(upper, "NVME"):
		return "SSD"
	case strings.Contains(upper, "USB"), strings.Contains(upper, "REMOVABLE"):
		return "USB"
	default:
		return ""
	}
}

// interfaceName prefers the MSFT_PhysicalDisk BusType code; falls back to the
// raw Win32_DiskDrive.InterfaceType (verbatim), else "".
func interfaceName(wd wmiDisk) string {
	if name := busTypeName(wd.MSFTBusType); name != "" {
		return name
	}
	switch wd.InterfaceType {
	case "IDE", "SCSI", "USB", "SATA", "SAS", "1394":
		return wd.InterfaceType
	}
	if strings.Contains(strings.ToUpper(wd.PNPID+" "+wd.Model), "NVME") {
		return "NVMe"
	}
	return ""
}

// busTypeName decodes MSFT_PhysicalDisk.BusType (Storage Management API).
func busTypeName(code int) string {
	switch code {
	case 1:
		return "SCSI"
	case 3:
		return "ATA"
	case 4:
		return "IEEE 1394"
	case 7:
		return "USB"
	case 8:
		return "RAID"
	case 9:
		return "iSCSI"
	case 10:
		return "SAS"
	case 11:
		return "SATA"
	case 12:
		return "SD"
	case 13:
		return "MMC"
	case 17:
		return "NVMe"
	case 18:
		return "SCM"
	case 19:
		return "UFS"
	default:
		return ""
	}
}

func classifyPartType(partType string) string {
	upper := strings.ToUpper(partType)
	if strings.Contains(upper, "SYSTEM") || strings.Contains(upper, "EFI") {
		return "FAT32"
	}
	if strings.Contains(upper, "RECOVERY") {
		return "NTFS"
	}
	return ""
}

// ---- WMI queries -----------------------------------------------------------

func queryWMIDisks(ctx context.Context) []wmiDisk {
	recs := wmi.QueryRecordsLive(ctx, "Win32_DiskDrive",
		"Index,Model,SerialNumber,MediaType,Size,InterfaceType,FirmwareRevision,BytesPerSector,TotalSectors,PNPDeviceID,Status", "")
	if len(recs) == 0 {
		return nil
	}

	msft := queryMSFTPhysicalDisks(ctx)

	disks := make([]wmiDisk, 0, len(recs))
	for _, r := range recs {
		idx := parseInt(r["Index"], -1)
		wd := wmiDisk{
			Index:         idx,
			Model:         strings.TrimSpace(r["Model"]),
			Serial:        strings.TrimSpace(r["SerialNumber"]),
			MediaType:     strings.TrimSpace(r["MediaType"]),
			Size:          parseUint(r["Size"]),
			InterfaceType: strings.TrimSpace(r["InterfaceType"]),
			Firmware:      strings.TrimSpace(r["FirmwareRevision"]),
			BytesPerSec:   int(parseUint(r["BytesPerSector"])),
			TotalSectors:  parseUint(r["TotalSectors"]),
			PNPID:         strings.TrimSpace(r["PNPDeviceID"]),
			Status:        strings.TrimSpace(r["Status"]),
		}
		if m, ok := msft[idx]; ok {
			wd.MSFTMediaCode = m.mediaCode
			wd.MSFTBusType = m.busType
			wd.SpindleRPM = m.spindleRPM
		}
		disks = append(disks, wd)
	}
	return disks
}

type msftPhys struct {
	mediaCode  int
	busType    int
	spindleRPM int
}

func queryMSFTPhysicalDisks(ctx context.Context) map[int]msftPhys {
	out := make(map[int]msftPhys)
	// Not present before Windows 8 / Server 2012 — an empty result is fine.
	for _, r := range wmi.QueryRecordsLive(ctx, "MSFT_PhysicalDisk",
		"DeviceId,MediaType,BusType,SpindleSpeed", `root\Microsoft\Windows\Storage`) {
		id := parseInt(r["DeviceId"], -1)
		if id < 0 {
			continue
		}
		spindle := parseInt(r["SpindleSpeed"], 0)
		// 0xFFFFFFFF means "unknown" for SpindleSpeed.
		if spindle == int(^uint32(0)) || spindle < 0 {
			spindle = 0
		}
		out[id] = msftPhys{
			mediaCode:  parseInt(r["MediaType"], 0),
			busType:    parseInt(r["BusType"], 0),
			spindleRPM: spindle,
		}
	}
	return out
}

func queryWMIPartitions(ctx context.Context) []wmiPartition {
	var result []wmiPartition
	for _, r := range wmi.QueryRecordsLive(ctx, "Win32_DiskPartition",
		"DiskIndex,Index,Name,Size,Type,Description", "") {
		result = append(result, wmiPartition{
			DiskIndex:   parseInt(r["DiskIndex"], -1),
			PartIndex:   parseInt(r["Index"], -1),
			Name:        strings.TrimSpace(r["Name"]),
			SizeBytes:   parseUint(r["Size"]),
			Type:        strings.TrimSpace(r["Type"]),
			Description: strings.TrimSpace(r["Description"]),
		})
	}
	return result
}

func buildDriveToDiskMap(ctx context.Context) (map[string]int, map[string]string) {
	driveToDisk := make(map[string]int)
	partRefToLetter := make(map[string]string)

	diskIdxByPart := queryDiskToPartitionMap(ctx)
	letterByPart := queryPartitionToLetterMap(ctx)

	for partRef, diskIdx := range diskIdxByPart {
		if letter, ok := letterByPart[partRef]; ok {
			driveToDisk[letter] = diskIdx
			partRefToLetter[partRef] = letter
		}
	}
	return driveToDisk, partRefToLetter
}

// queryDiskToPartitionMap maps "diskIdx,partIdx" -> diskIdx from the
// Win32_DiskDriveToDiskPartition association (Antecedent=drive, Dependent=partition).
func queryDiskToPartitionMap(ctx context.Context) map[string]int {
	result := make(map[string]int)
	for _, r := range wmi.QueryRecordsLive(ctx, "Win32_DiskDriveToDiskPartition",
		"Antecedent,Dependent", "") {
		diskIdx := parsePhysicalDrive(r["Antecedent"])
		partIdx := parsePartitionNumber(r["Dependent"])
		if diskIdx < 0 || partIdx < 0 {
			continue
		}
		result[partKey(diskIdx, partIdx)] = diskIdx
	}
	return result
}

// queryPartitionToLetterMap maps "diskIdx,partIdx" -> drive letter from the
// Win32_LogicalDiskToPartition association (Antecedent=partition, Dependent=logical disk).
func queryPartitionToLetterMap(ctx context.Context) map[string]string {
	result := make(map[string]string)
	for _, r := range wmi.QueryRecordsLive(ctx, "Win32_LogicalDiskToPartition",
		"Antecedent,Dependent", "") {
		diskIdx, partIdx := parseDiskAndPartition(r["Antecedent"])
		letter := extractDriveLetter(r["Dependent"])
		if diskIdx < 0 || letter == "" {
			continue
		}
		result[partKey(diskIdx, partIdx)] = letter
	}
	return result
}

// ---- association __PATH string parsers -----------------------------------

func wpDescription(wp wmiPartition) string {
	if wp.Description != "" {
		return wp.Description
	}
	return wp.Type
}

func leadingDigits(s string) string {
	for i, ch := range s {
		if ch < '0' || ch > '9' {
			return s[:i]
		}
	}
	return s
}

func parsePhysicalDrive(value string) int {
	idx := strings.Index(value, "PHYSICALDRIVE")
	if idx < 0 {
		return -1
	}
	return parseInt(leadingDigits(value[idx+len("PHYSICALDRIVE"):]), -1)
}

func parsePartitionNumber(value string) int {
	idx := strings.Index(value, "Partition #")
	if idx < 0 {
		return -1
	}
	return parseInt(leadingDigits(value[idx+len("Partition #"):]), -1)
}

func parseDiskAndPartition(value string) (int, int) {
	diskIdx := strings.Index(value, "Disk #")
	partIdx := strings.Index(value, "Partition #")
	if diskIdx < 0 || partIdx < 0 {
		return -1, -1
	}
	return parseInt(leadingDigits(value[diskIdx+len("Disk #"):]), -1),
		parseInt(leadingDigits(value[partIdx+len("Partition #"):]), -1)
}

func extractDriveLetter(value string) string {
	idx := strings.Index(value, `DeviceID="`)
	if idx < 0 {
		return ""
	}
	rest := value[idx+len(`DeviceID="`):]
	end := strings.Index(rest, `"`)
	if end < 0 {
		return ""
	}
	return strings.TrimSuffix(rest[:end], ":")
}

// ---- small parse helpers -------------------------------------------------

func parseInt(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}

func parseUint(s string) uint64 {
	n, _ := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	return n
}

func collectSmartWindows(ctx context.Context, d *DiskInfo) []output.Warning {
	target := ""
	for _, p := range d.Partitions {
		if !p.Hidden && p.MountPoint != "" {
			target = p.MountPoint
			break
		}
	}
	if target == "" {
		if d.DeviceName == "" {
			return nil
		}
		target = "/dev/" + d.DeviceName
	}
	if !strings.HasPrefix(target, "/dev/") && !strings.HasSuffix(target, ":") {
		target += ":"
	}

	smartCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	out, _, err := ExecSmartctl(smartCtx, "-A", target)
	if err != nil {
		return nil
	}
	parseSmartOutput(string(out), d)
	return nil
}
