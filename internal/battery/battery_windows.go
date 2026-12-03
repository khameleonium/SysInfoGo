package battery

import (
	"context"
	"fmt"
	"strconv"

	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/wmi"
)

func collect(ctx context.Context) (*Info, []output.Warning, error) {
	records := wmi.QueryRecords(ctx, "Win32_Battery", "BatteryStatus,EstimatedChargeRemaining,EstimatedRunTime", "")
	if len(records) == 0 {
		return &Info{Present: false}, nil, nil
	}

	record := records[0]
	info := &Info{Present: true}

	status, _ := strconv.Atoi(record["BatteryStatus"])
	// Per Microsoft Win32_Battery.BatteryStatus:
	// 1=Discharging, 2=AC/Unknown, 3=Fully Charged, 4=Low, 5=Critical,
	// 6=Charging, 7=Charging+High, 8=Charging+Low, 9=Charging+Critical, 11=Partially Charged.
	switch status {
	case 1, 4, 5:
		info.Status = "разряжается"
	case 2:
		info.Status = "подключена к сети"
	case 3:
		info.Status = "заряжена"
	case 6, 7, 8, 9:
		info.Status = "заряжается"
	default:
		info.Status = "неизвестно"
	}

	if val, ok := record["EstimatedChargeRemaining"]; ok && val != "" {
		if pct, err := strconv.ParseFloat(val, 64); err == nil {
			info.ChargePct = pct
		}
	}
	if val, ok := record["EstimatedRunTime"]; ok && val != "" {
		// Windows reports 71582788 (0xFFFFFFFF/60, ~136 years) when running on AC power.
		if mins, err := strconv.Atoi(val); err == nil && mins > 0 && mins < 71582788 {
			info.TimeRemain = fmt.Sprintf("%dм", mins)
		}
	}

	return info, nil, nil
}
