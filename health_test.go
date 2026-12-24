package main

import "testing"

func TestRootDiskSharedAPFSSpace(t *testing.T) {
	mac := parseRootDisk("Filesystem 1024-blocks Used Available Capacity iused ifree %iused Mounted on\n/dev/disk3s1s1 1000000 10000 90000 10% 123 456 21% /\n", "darwin")
	if mac["total"] != float64(1024000000) || mac["used"] != float64(931840000) || mac["pct"] != float64(91) {
		t.Errorf("expected APFS container at 91%%, got %v", mac)
	}
	// Linux reserves blocks. The filesystem's Used and Use% columns are authoritative.
	linux := parseRootDisk("Filesystem 1024-blocks Used Available Use% Mounted on\n/dev/root 1000000 800000 150000 85% /\n", "linux")
	if linux["used"] != float64(819200000) || linux["pct"] != float64(85) {
		t.Errorf("expected Linux df usage excluding reserved blocks, got %v", linux)
	}
}
