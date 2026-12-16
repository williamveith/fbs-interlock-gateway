package applog

import (
	"context"
	"syscall"
	"time"
	"unsafe"
)

func processCPU() (time.Duration, bool) {
	p, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0, false
	}
	var created, exited, kernel, user syscall.Filetime
	if syscall.GetProcessTimes(p, &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	// Process times are 100 ns durations, not FILETIME timestamps.
	ticks := func(t syscall.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
	return time.Duration(ticks(kernel)+ticks(user)) * 100, true
}

// K32GetProcessMemoryInfo is exported by the Windows system DLL kernel32.
var memoryInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

func residentBytes(_ context.Context) (uint64, bool) {
	p, err := syscall.GetCurrentProcess()
	if err != nil || memoryInfo.Find() != nil {
		return 0, false
	}
	// Windows PROCESS_MEMORY_COUNTERS. Only the current working set is used.
	var m struct {
		size, faults               uint32
		peakWorkingSet, workingSet uintptr
		quotasAndPagefile          [6]uintptr
	}
	m.size = uint32(unsafe.Sizeof(m))
	ok, _, _ := memoryInfo.Call(uintptr(p), uintptr(unsafe.Pointer(&m)), uintptr(m.size))
	return uint64(m.workingSet), ok != 0
}
