package applog

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArchiveOptionBoundaries(t *testing.T) {
	opts := DefaultOptions()
	now := time.Date(2026, 4, 30, 0, 0, 0, 0, time.UTC)
	expired, preferred := opts.retentionCutoffs(now)
	if !expired.Equal(now.AddDate(0, 0, -30)) || !preferred.Equal(now.AddDate(0, 0, -14)) {
		t.Fatalf("unexpected cutoffs %v %v", expired, preferred)
	}
	opts = testOptions()
	opts.MaxFileBytes = int64(opts.MaxRecordBytes)
	opts.MaxTotalBytes = opts.MaxFileBytes
	for _, age := range []time.Duration{0, opts.MaxAge} {
		opts.PreferredMinAge = age
		if err := validateOptions(opts); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		field string
		zero  func(*Options)
	}{
		{"MaxAge", func(o *Options) { o.MaxAge = 0 }},
		{"MaxFileBytes", func(o *Options) { o.MaxFileBytes = 0 }},
		{"MaxTotalBytes", func(o *Options) { o.MaxTotalBytes = 0 }},
	} {
		o := testOptions()
		tc.zero(&o)
		if err := validateOptions(o); err == nil || err.Error() != "application log "+tc.field+" must be greater than zero" {
			t.Errorf("wrong %s validation: %v", tc.field, err)
		}
	}
}

func openContractStore(t *testing.T, opts Options) *Store {
	t.Helper()
	s, err := Open(t.TempDir(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func TestArchiveRotationAndCleanupBoundaries(t *testing.T) {
	opts := testOptions()
	opts.MaxFileBytes = 8
	opts.MaxRecordBytes = 8
	opts.CleanupEveryBytes = 8
	s := openContractStore(t, opts)
	write := func(data string, seq uint64, size, gc int64) {
		t.Helper()
		if n, err := s.Write([]byte(data)); n != len(data) || err != nil {
			t.Fatal(n, err)
		}
		if s.writeDisabled || s.fileSequence != seq || s.currentSize != size || s.bytesSinceGC != gc {
			t.Fatalf("after %q: disabled=%t sequence=%d size=%d gc=%d", data, s.writeDisabled, s.fileSequence, s.currentSize, s.bytesSinceGC)
		}
	}
	write("abc", 1, 3, 3)
	write("defgh", 1, 8, 0)
	write("i", 2, 1, 1)
	s.currentDay = "2000-01-01"
	write("j", 3, 1, 2)
	if err := s.file.Close(); err != nil {
		t.Fatal(err)
	}
	s.file = nil
	write("k", 4, 1, 3)
}

func TestRecordLimitAndMarker(t *testing.T) {
	data := bytes.Repeat([]byte{'x'}, len(truncationMarker))
	if !bytes.Equal(truncateRecord(data, len(data)), data) {
		t.Fatal("truncated a fitting record")
	}
	for _, n := range []int{len(data) - 1, len(data), len(data) + 1} {
		got := truncateRecord(append(data, 'x', 'x'), n)
		want := strings.Repeat("x", max(0, n-len(data))) + truncationMarker[:min(n, len(data))]
		if string(got) != want {
			t.Fatalf("limit %d got %q", n, got)
		}
	}
}

func TestClosedAndDisabledArchive(t *testing.T) {
	var empty *Store
	if err := empty.Close(); err != nil {
		t.Fatal(err)
	}
	s := openContractStore(t, testOptions())
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s.disableWrites(errors.New("late maintenance error"))
	if s.writeDisabled {
		t.Fatal("closed store disabled twice")
	}
	s = openContractStore(t, testOptions())
	if err := s.file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.snapshots(); err == nil || !strings.Contains(err.Error(), "flush active application log") {
		t.Fatalf("flush error: %v", err)
	}
	s.disableWritesLocked()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRetentionHardLimit(t *testing.T) {
	opts := testOptions()
	opts.MaxRecordBytes = 4
	opts.MaxFileBytes = 4
	opts.MaxTotalBytes = 4
	s := openContractStore(t, opts)
	if _, err := s.Write([]byte("1234")); err != nil {
		t.Fatal(err)
	}
	// A more recent inactive file must be removed before the active one.
	extra := filepath.Join(s.dir, "log-extra.log")
	if err := os.WriteFile(extra, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(extra, future, future); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(extra); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("extra file: %v", err)
	}
	if err := s.cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.file.Write([]byte("!")); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanup(); err == nil || !strings.Contains(err.Error(), "remain above hard limit") {
		t.Fatalf("oversized active file: %v", err)
	}
	if _, err := os.Stat(s.currentPath); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveTieBreakAndDirectoryFilter(t *testing.T) {
	dir := t.TempDir()
	stamp := time.Unix(1700000000, 0)
	for _, name := range []string{"log-z.log", "log-a.log", "log-old.log", "unrelated"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		modified := stamp
		if name == "log-old.log" {
			modified = stamp.Add(-time.Hour)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "log-dir.log"), 0700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		want := e.Name() == "log-a.log" || e.Name() == "log-z.log" || e.Name() == "log-old.log"
		if isArchiveEntry(e) != want {
			t.Errorf("incorrect classification %q", e.Name())
		}
	}
	s := &Store{dir: dir}
	files, err := s.listLogFiles()
	if err != nil || len(files) != 3 || files[0].name != "log-old.log" || files[1].name != "log-a.log" || files[2].name != "log-z.log" {
		t.Fatalf("files %v, error %v", files, err)
	}
}

func TestRetentionStopsExactlyAtCap(t *testing.T) {
	opts := testOptions()
	opts.MaxTotalBytes = opts.MaxFileBytes
	s := openContractStore(t, opts)
	path := filepath.Join(s.dir, "log-prior.log")
	if err := os.WriteFile(path, make([]byte, opts.MaxTotalBytes), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("removed file at exact capacity: %v", err)
	}
}

// Either file alone would free enough space. Prefer the older archive
// even when its filename sorts after the more recent archive.
func TestRetentionPrefersOlderArchive(t *testing.T) {
	opts := testOptions()
	opts.MaxTotalBytes = opts.MaxFileBytes
	s := openContractStore(t, opts)
	now := time.Now()
	old := filepath.Join(s.dir, "log-z.log")
	recent := filepath.Join(s.dir, "log-a.log")
	for _, file := range []struct {
		path string
		age  time.Duration
	}{
		{recent, time.Hour}, {old, opts.PreferredMinAge + time.Hour},
	} {
		if err := os.WriteFile(file.path, make([]byte, opts.MaxFileBytes), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := now.Add(-file.age)
		if err := os.Chtimes(file.path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old archive still present or inaccessible: %v", err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Fatalf("recent archive lost: %v", err)
	}
}
