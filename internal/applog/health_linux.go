package applog

import (
	"bytes"
	"context"
	"os"
)

func residentBytes(_ context.Context) (uint64, bool) {
	// statm reports the current resident set in pages. Maxrss is a peak.
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, false
	}
	return statmRSS(data)
}

func statmRSS(data []byte) (uint64, bool) {
	fields := bytes.Fields(data)
	if len(fields) < 2 {
		return 0, false
	}
	return parseRSS(string(fields[1]), uint64(os.Getpagesize()))
}
