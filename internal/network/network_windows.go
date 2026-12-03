package network

import (
	"context"
	"fmt"
	"strings"

	"github.com/shirou/gopsutil/v4/net"
	"github.com/user/sysinfogo/internal/output"
	"github.com/user/sysinfogo/internal/wmi"
)

func collect(ctx context.Context) (*Info, []output.Warning, error) {
	interfaces, err := net.InterfacesWithContext(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("network interfaces: %w", err)
	}

	counters, _ := net.IOCountersWithContext(ctx, true)

	var result []InterfaceInfo
	for _, iface := range interfaces {
		ni := InterfaceInfo{
			Name:   iface.Name,
			MAC:    iface.HardwareAddr,
			MTU:    iface.MTU,
			Status: "down",
		}
		for _, f := range iface.Flags {
			if strings.ToLower(f) == "up" {
				ni.Status = "up"
				break
			}
		}
		for _, addr := range iface.Addrs {
			if strings.Contains(addr.Addr, ":") {
				ni.IPv6 = append(ni.IPv6, addr.Addr)
			} else {
				ni.IPv4 = append(ni.IPv4, addr.Addr)
			}
		}

		for _, c := range counters {
			if c.Name == iface.Name {
				ni.BytesSent = c.BytesSent
				ni.BytesRecv = c.BytesRecv
				ni.PacketsSent = c.PacketsSent
				ni.PacketsRecv = c.PacketsRecv
				ni.ErrorsIn = c.Errin
				ni.ErrorsOut = c.Errout
				break
			}
		}

		result = append(result, ni)
	}

	dns := collectDNS(ctx)
	return &Info{Interfaces: result, DNSServers: dns}, nil, nil
}

// collectDNS queries DNS servers natively via WMI Win32_NetworkAdapterConfiguration,
// avoiding localized/CP866 `ipconfig /all` text parsing.
func collectDNS(ctx context.Context) []string {
	recs := wmi.QueryRecordsLive(ctx, "Win32_NetworkAdapterConfiguration", "IPEnabled,DNSServerSearchOrder", "")
	seen := make(map[string]struct{})
	var dns []string
	for _, r := range recs {
		if !strings.EqualFold(r["IPEnabled"], "true") {
			continue
		}
		raw := r["DNSServerSearchOrder"]
		if raw == "" {
			continue
		}
		for _, addr := range strings.Split(raw, ",") {
			addr = strings.TrimSpace(addr)
			if addr == "" {
				continue
			}
			if _, ok := seen[addr]; !ok {
				seen[addr] = struct{}{}
				dns = append(dns, addr)
			}
		}
	}
	return dns
}
