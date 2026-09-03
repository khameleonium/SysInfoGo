package web

import "testing"

func TestSafeDeviceRegex(t *testing.T) {
	valid := []string{
		"sda", "sdb1", "nvme0n1", "pd0", "pd12", "disk0",
		"/dev/sda", "/dev/nvme0n1", "/dev/disk0s1",
	}
	for _, d := range valid {
		if !safeDeviceRegex.MatchString(d) {
			t.Errorf("expected %q to be accepted", d)
		}
	}

	invalid := []string{
		"", "..", "../etc/passwd", "/dev/../root", "sda/../sdb",
		"/etc/passwd", "a b", "sda;reboot", "\\\\.\\PHYSICALDRIVE0",
		"/dev//sda", ".hidden",
	}
	for _, d := range invalid {
		if safeDeviceRegex.MatchString(d) {
			t.Errorf("expected %q to be rejected", d)
		}
	}
}
