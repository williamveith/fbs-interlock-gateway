//go:build linux || darwin

package applog

import (
	"strconv"
	"syscall"
	"time"
)

func processCPU() (time.Duration, bool) {
	var usage syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &usage) != nil {
		return 0, false
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano()), true
}

// Linux reports pages and macOS reports KiB.
func parseRSS(value string, unit uint64) (uint64, bool) {
	n, err := strconv.ParseUint(value, 10, 64)
	return n * unit, err == nil
}
