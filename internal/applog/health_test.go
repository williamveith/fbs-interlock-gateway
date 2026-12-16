package applog

import (
	"context"
	"log"
	"strings"
	"testing"
	"time"
)

func TestCPUPercent(t *testing.T) {
	start := counters{at: time.Now(), cpu: time.Second, cpuOK: true}
	for _, tt := range []struct {
		elapsed, cpu time.Duration
		valid        bool
		want         string
	}{
		{2 * time.Second, 0, true, "0.00"},
		{2 * time.Second, 500 * time.Millisecond, true, "25.00"},
		{2 * time.Second, 3 * time.Second, true, "150.00"},
		{0, 0, true, "unavailable"},
		{time.Second, -time.Second, true, "unavailable"},
		{time.Second, time.Second, false, "unavailable"},
	} {
		next := counters{at: start.at.Add(tt.elapsed), cpu: start.cpu + tt.cpu, cpuOK: tt.valid}
		if got := cpuPercent(start, next); got != tt.want {
			t.Errorf("elapsed=%s cpu=%s got %s, want %s", tt.elapsed, tt.cpu, got, tt.want)
		}
	}
}

type healthSink chan string

func (s healthSink) Write(p []byte) (int, error) {
	select {
	case s <- string(p):
	default:
	}
	return len(p), nil
}

func TestHealthLogWithoutArchive(t *testing.T) {
	sink := make(healthSink, 1)
	defer log.SetOutput(log.Writer())
	log.SetOutput(sink)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); logHealth(ctx, nil, 10*time.Millisecond) }()
	select {
	case line := <-sink:
		for _, field := range []string{"PROCESS_HEALTH ", "interval_ms=", "cpu_percent=", "rss_bytes=", "goroutines=", "alloc_bytes_delta=", "heap_bytes=", "gc_cycles_total=", "gc_cycles_delta=", "gc_cpu_seconds_est_total=", "archive_dropped_total=disabled"} {
			if !strings.Contains(line, field) {
				t.Errorf("missing %s in %s", field, line)
			}
		}
		if strings.Contains(line, "unavailable") || strings.Contains(line, "rss_bytes=0 ") {
			t.Errorf("missing process counters: %s", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing health record")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("sampler failed to stop")
	}
}
