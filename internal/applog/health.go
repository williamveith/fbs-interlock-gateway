package applog

import (
	"context"
	"log"
	"runtime/metrics"
	"strconv"
	"time"
)

// StartHealthLog runs one sampler per gateway, independently of request
// traffic and archive availability. Stop it before restoring the log writer.
func StartHealthLog(archive *AsyncStore) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		logHealth(ctx, archive, time.Minute)
	}()
	return func() { cancel(); <-done }
}

type counters struct {
	at                time.Time
	cpu               time.Duration
	cpuOK             bool
	cycles, allocated uint64
}

func cpuPercent(prev, now counters) string {
	elapsed := now.at.Sub(prev.at)
	if !prev.cpuOK || !now.cpuOK || elapsed <= 0 || now.cpu < prev.cpu {
		return "unavailable"
	}
	// One logical CPU fully occupied for the interval is 100%.
	return strconv.FormatFloat(100*float64(now.cpu-prev.cpu)/float64(elapsed), 'f', 2, 64)
}

func (now counters) deltas(prev counters) (allocated, cycles uint64) {
	return now.allocated - prev.allocated, now.cycles - prev.cycles
}

func logHealth(ctx context.Context, archive *AsyncStore, interval time.Duration) {
	// Reuse the narrow set of runtime metrics. No forced GC or heap walk.
	samples := []metrics.Sample{
		{Name: "/gc/cycles/total:gc-cycles"},
		{Name: "/gc/heap/allocs:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/sched/goroutines:goroutines"},
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
	}
	sample := func() counters {
		metrics.Read(samples)
		cpu, ok := processCPU()
		return counters{at: time.Now(), cpu: cpu, cpuOK: ok, cycles: samples[0].Value.Uint64(), allocated: samples[1].Value.Uint64()}
	}
	prev := sample()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := sample()
			rss := "unavailable"
			if bytes, ok := residentBytes(ctx); ok {
				rss = strconv.FormatUint(bytes, 10)
			}
			if ctx.Err() != nil {
				return
			}
			dropped := "disabled"
			if archive != nil {
				dropped = strconv.FormatUint(archive.Dropped(), 10)
			}
			allocated, cycles := now.deltas(prev)
			log.Printf("PROCESS_HEALTH interval_ms=%d cpu_percent=%s rss_bytes=%s heap_bytes=%d alloc_bytes_delta=%d goroutines=%d gc_cycles_delta=%d gc_cycles_total=%d gc_cpu_seconds_est_total=%.6f archive_dropped_total=%s",
				now.at.Sub(prev.at).Milliseconds(), cpuPercent(prev, now), rss,
				samples[2].Value.Uint64(), allocated, samples[3].Value.Uint64(),
				cycles, now.cycles, samples[4].Value.Float64(), dropped)
			prev = now
		}
	}
}
