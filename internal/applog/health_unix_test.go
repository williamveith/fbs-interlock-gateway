//go:build linux || darwin

package applog

import "testing"

func TestResidentUnitConversion(t *testing.T) {
	for _, unit := range []uint64{1024, 4096, 16384} {
		if n, ok := parseRSS("23", unit); !ok || n != 23*unit {
			t.Fatalf("unit %d: %d %v", unit, n, ok)
		}
	}
	if _, ok := parseRSS("invalid", 1024); ok {
		t.Fatal("invalid RSS accepted")
	}
}
