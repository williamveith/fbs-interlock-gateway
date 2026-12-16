package applog

import (
	"bytes"
	"context"
	"os"
	"strconv"
)

func residentBytes(_ context.Context) (uint64, bool) {
	// statm reports the current resident set in pages. Maxrss is a peak.
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, false
	}
	fields := bytes.Fields(data)
	if len(fields) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseUint(string(fields[1]), 10, 64)
	return pages * uint64(os.Getpagesize()), err == nil
}
