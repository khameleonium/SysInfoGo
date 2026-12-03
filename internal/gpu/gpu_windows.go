package gpu

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/wmi"
)

func collect(ctx context.Context) (*Info, []output.Warning, error) {
	var warns []output.Warning
	var gpus []GPUInfo
	var displays []DisplayInfo

	for _, record := range wmi.QueryRecords(ctx, "Win32_VideoController",
		"Name,AdapterRAM,DriverVersion,VideoProcessor,PNPDeviceID,CurrentHorizontalResolution,CurrentVerticalResolution,CurrentRefreshRate", "") {
		name := record["Name"]
		if name == "" {
			name = record["VideoProcessor"]
		}
		if name == "" {
			continue
		}

		pnpID := record["PNPDeviceID"]
		hRes, _ := strconv.Atoi(record["CurrentHorizontalResolution"])
		vRes, _ := strconv.Atoi(record["CurrentVerticalResolution"])
		refresh, _ := strconv.Atoi(record["CurrentRefreshRate"])

		if isVirtualAdapter(name, pnpID) {
			disp := DisplayInfo{Name: name, IsVirtual: true, RefreshRate: refresh}
			if hRes > 0 && vRes > 0 {
				disp.Resolution = fmt.Sprintf("%dx%d", hRes, vRes)
			}
			displays = append(displays, disp)
			continue
		}

		g := GPUInfo{
			Name:          name,
			Vendor:        detectVendor(name),
			DriverVersion: record["DriverVersion"],
		}
		if ramBytes, err := strconv.ParseInt(record["AdapterRAM"], 10, 64); err == nil && ramBytes > 0 {
			g.VRAMMB = int(ramBytes / (1024 * 1024))
		}

		if g.Vendor == "NVIDIA" {
			warns = append(warns, collectNvidia(ctx, &g)...)
		}
		gpus = append(gpus, g)

		if hRes > 0 && vRes > 0 {
			displays = append(displays, DisplayInfo{
				Name:        name + " Display",
				Resolution:  fmt.Sprintf("%dx%d", hRes, vRes),
				RefreshRate: refresh,
				GPUName:     name,
			})
		}
	}

	// Also check Win32_DesktopMonitor for physical monitors.
	for _, rec := range wmi.QueryRecords(ctx, "Win32_DesktopMonitor",
		"Name,MonitorManufacturer,PNPDeviceID,ScreenWidth,ScreenHeight", "") {
		mName := rec["Name"]
		w, _ := strconv.Atoi(rec["ScreenWidth"])
		h, _ := strconv.Atoi(rec["ScreenHeight"])
		if mName == "" || w <= 0 || h <= 0 {
			continue
		}

		fullName := mName
		if mMan := rec["MonitorManufacturer"]; mMan != "" && !strings.Contains(fullName, mMan) {
			fullName = mMan + " " + mName
		}
		res := fmt.Sprintf("%dx%d", w, h)

		duplicate := false
		for _, d := range displays {
			if d.Resolution == res && !d.IsVirtual {
				duplicate = true
				break
			}
		}
		if !duplicate {
			displays = append(displays, DisplayInfo{Name: fullName, Resolution: res})
		}
	}

	return &Info{GPUs: gpus, Displays: displays}, warns, nil
}

func isVirtualAdapter(name, pnpID string) bool {
	upperName := strings.ToUpper(name)
	upperPNP := strings.ToUpper(pnpID)
	if strings.HasPrefix(upperPNP, "ROOT\\") {
		return true
	}
	virtualKeywords := []string{
		"VIRTUAL", "INDIRECT", "PARSEC", "CITRIX", "SPACEDESK", "MIRAGE",
		"REMOTE", "BASIC DISPLAY", "SOFTWARE RENDERER", "LUMINON", "HYPER-V",
	}
	for _, kw := range virtualKeywords {
		if strings.Contains(upperName, kw) {
			return true
		}
	}
	return false
}

func collectNvidia(ctx context.Context, g *GPUInfo) []output.Warning {
	if g.Vendor != "NVIDIA" {
		return nil
	}
	smartCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	cmd := exec.CommandContext(smartCtx, "nvidia-smi",
		"--query-gpu=name,temperature.gpu,utilization.gpu,utilization.memory,fan.speed,power.draw,memory.total",
		"--format=csv,noheader,nounits")
	out, err := cmd.Output()
	if err != nil {
		return []output.Warning{{
			Section: "gpu",
			Message: "nvidia-smi не найден или недоступен",
			OSHint:  "Убедитесь, что драйверы NVIDIA корректно установлены",
		}}
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		return nil
	}
	// On multi-NVIDIA hosts, match by GPU name when possible; otherwise use the first line.
	chosen := lines[0]
	targetLower := strings.ToLower(strings.TrimSpace(g.Name))
	for _, ln := range lines {
		parts := strings.SplitN(ln, ",", 2)
		if len(parts) > 0 && targetLower != "" {
			smiName := strings.ToLower(strings.TrimSpace(parts[0]))
			if smiName != "" && (strings.Contains(targetLower, smiName) || strings.Contains(smiName, targetLower)) {
				chosen = ln
				break
			}
		}
	}

	fields := strings.Split(strings.TrimSpace(chosen), ",")
	if len(fields) >= 2 {
		fmt.Sscanf(strings.TrimSpace(fields[1]), "%f", &g.TempC)
	}
	if len(fields) >= 3 {
		fmt.Sscanf(strings.TrimSpace(fields[2]), "%f", &g.GPULoadPct)
	}
	if len(fields) >= 4 {
		fmt.Sscanf(strings.TrimSpace(fields[3]), "%f", &g.VRAMLoadPct)
	}
	if len(fields) >= 5 {
		fmt.Sscanf(strings.TrimSpace(fields[4]), "%f", &g.FanSpeedPct)
	}
	if len(fields) >= 6 {
		fmt.Sscanf(strings.TrimSpace(fields[5]), "%f", &g.PowerWatts)
	}
	if len(fields) >= 7 {
		var totalMB int
		if _, err := fmt.Sscanf(strings.TrimSpace(fields[6]), "%d", &totalMB); err == nil && totalMB > 0 {
			g.VRAMMB = totalMB
		}
	}

	return nil
}

func detectVendor(name string) string {
	upper := strings.ToUpper(name)
	if strings.Contains(upper, "NVIDIA") {
		return "NVIDIA"
	}
	if strings.Contains(upper, "AMD") || strings.Contains(upper, "RADEON") {
		return "AMD"
	}
	if strings.Contains(upper, "INTEL") {
		return "Intel"
	}
	return ""
}
