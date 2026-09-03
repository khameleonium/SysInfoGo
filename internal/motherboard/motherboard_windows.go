package motherboard

import (
	"context"

	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/wmi"
)

func collect(ctx context.Context) (*Info, []output.Warning, error) {
	info := &Info{}

	collectWMI(ctx, info)

	return info, nil, nil
}

func collectWMI(ctx context.Context, info *Info) {
	if r := wmi.QueryRecords(ctx, "Win32_BaseBoard", "Manufacturer,Product,SerialNumber", ""); len(r) > 0 {
		info.Manufacturer = r[0]["Manufacturer"]
		info.Model = r[0]["Product"]
		info.Serial = r[0]["SerialNumber"]
	}

	if r := wmi.QueryRecords(ctx, "Win32_BIOS", "Manufacturer,SMBIOSBIOSVersion,ReleaseDate", ""); len(r) > 0 {
		info.BiosVendor = r[0]["Manufacturer"]
		info.BiosVersion = r[0]["SMBIOSBIOSVersion"]
		info.BiosDate = r[0]["ReleaseDate"]
		if len(info.BiosDate) >= 8 {
			info.BiosDate = info.BiosDate[:4] + "-" + info.BiosDate[4:6] + "-" + info.BiosDate[6:8]
		}
	}
}
