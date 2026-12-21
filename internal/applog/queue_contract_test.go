package applog

import (
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestQueueByteBudget(t *testing.T) {
	s := openContractStore(t, testOptions())
	// Model an already queued backlog without allocating eight megabytes.
	a := &AsyncStore{store: s, queue: make(chan archiveJob, 3), queuedBytes: asyncQueueBytes - 3}
	if _, err := a.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if a.queuedBytes != asyncQueueBytes || len(a.queue) != 1 || a.Dropped() != 0 {
		t.Fatal("exact fit rejected or counted incorrectly")
	}
	if _, err := a.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if a.queuedBytes != asyncQueueBytes || len(a.queue) != 1 || a.Dropped() != 1 {
		t.Fatal("overflow was not dropped exactly once")
	}
}

func TestAsyncDropReports(t *testing.T) {
	s := openContractStore(t, testOptions())
	f, err := os.CreateTemp(t.TempDir(), "warnings")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = old }()
	synctest.Test(t, func(t *testing.T) {
		a := NewAsyncStore(s)
		defer func() {
			if err := a.Close(t.Context()); err != nil {
				t.Error(err)
			}
		}()
		if _, err := a.Write([]byte("abc")); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		a.mu.Lock()
		remaining := a.queuedBytes
		a.mu.Unlock()
		if remaining != 0 {
			t.Errorf("queued after drain: %d", remaining)
		}
		for _, count := range []uint64{2, 2, 5} {
			a.dropped.Store(count)
			time.Sleep(time.Minute)
			synctest.Wait()
		}
	})
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(got) != 3 || !strings.Contains(got[0], "dropped 2 log records in the last minute (total=2)") || !strings.Contains(got[1], "dropped 3 log records in the last minute (total=5)") || !strings.Contains(got[2], "dropped 5 records total") {
		t.Fatalf("unexpected drop reports: %q", data)
	}
}

func TestHealthCounterDeltas(t *testing.T) {
	before := counters{allocated: 250, cycles: 7}
	after := counters{allocated: 375, cycles: 10}
	if n, gc := after.deltas(before); n != 125 || gc != 3 {
		t.Fatalf("deltas = %d, %d", n, gc)
	}
}
