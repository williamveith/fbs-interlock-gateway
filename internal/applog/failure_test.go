package applog

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOpenRejectsUnsafeLimitsBeforeCreatingDirectory(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Options)
	}{
		{"no retention", func(o *Options) { o.MaxAge = 0 }},
		{"negative preference", func(o *Options) { o.PreferredMinAge = -1 }},
		{"preference exceeds retention", func(o *Options) { o.PreferredMinAge = o.MaxAge + time.Second }},
		{"no file limit", func(o *Options) { o.MaxFileBytes = 0 }},
		{"no total limit", func(o *Options) { o.MaxTotalBytes = 0 }},
		{"file exceeds total", func(o *Options) { o.MaxFileBytes = o.MaxTotalBytes + 1 }},
		{"no record limit", func(o *Options) { o.MaxRecordBytes = 0 }},
		{"record exceeds file", func(o *Options) { o.MaxRecordBytes = int(o.MaxFileBytes) + 1 }},
		{"no cleanup", func(o *Options) { o.CleanupEveryBytes = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := testOptions()
			tc.change(&opts)
			path := filepath.Join(t.TempDir(), "logs")
			if store, err := Open(path, opts); err == nil {
				store.Close()
				t.Fatal("invalid limits accepted")
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("archive created before validation: %v", err)
			}
		})
	}
}

func TestRetentionRemovesOnlyExpiredManagedFiles(t *testing.T) {
	dir := t.TempDir()
	opts := testOptions()
	old := time.Now().Add(-opts.MaxAge - time.Hour)
	for _, name := range []string{"log-expired.log", "keep.log", "log-fresh.log"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if name != "log-fresh.log" {
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	store, err := Open(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := os.Stat(filepath.Join(dir, "log-expired.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired file survived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.log")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := store.Export(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "log-fresh.log") || strings.Contains(out.String(), "keep.log") {
		t.Fatal("export included unmanaged data or omitted recent records")
	}
}

func TestArchiveFailurePreservesPrimaryLogging(t *testing.T) {
	for _, failure := range []string{"write", "rotate", "cleanup"} {
		t.Run(failure, func(t *testing.T) {
			opts := testOptions()
			opts.CleanupEveryBytes = 1
			store, err := Open(t.TempDir(), opts)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			switch failure {
			case "write":
				if err := store.file.Close(); err != nil {
					t.Fatal(err)
				}
			case "rotate", "cleanup":
				// An ordinary file cannot act as a log directory, even as root.
				store.dir = store.currentPath
				if failure == "rotate" {
					store.currentDay = "yesterday"
				}
			}
			var primary bytes.Buffer
			writer := io.MultiWriter(&primary, store)
			for _, text := range []string{"before\n", "after\n"} {
				if n, err := io.WriteString(writer, text); err != nil || n != len(text) {
					t.Fatalf("primary logging interrupted: n=%d err=%v", n, err)
				}
			}
			if primary.String() != "before\nafter\n" || !store.writeDisabled || store.file != nil {
				t.Fatal("archive failure did not isolate the affected writer")
			}
		})
	}
}

func TestArchiveCanceledDrainCanBeRetried(t *testing.T) {
	store, err := Open(t.TempDir(), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	archive := NewAsyncStore(store)
	defer archive.Close(t.Context())
	func() {
		// Keep the first accepted record in flight until Close times out.
		store.mu.Lock()
		defer store.mu.Unlock()
		if _, err := archive.Write([]byte("accepted\n")); err != nil {
			t.Fatal(err)
		}
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		if err := archive.Flush(canceled); !errors.Is(err, context.Canceled) {
			t.Fatalf("blocked flush returned %v", err)
		}
		if err := archive.Close(canceled); !errors.Is(err, context.Canceled) {
			t.Fatalf("blocked close returned %v", err)
		}
		if store.closed {
			t.Fatal("closed the file under a pending writer")
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := archive.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := archive.Export(ctx, io.Discard); err == nil {
		t.Fatal("closed queue accepted an export")
	}
	data, err := os.ReadFile(store.currentPath)
	if err != nil || string(data) != "accepted\n" {
		t.Fatalf("lost accepted record: %v", err)
	}
}

type exportWriter func([]byte) (int, error)

func (write exportWriter) Write(p []byte) (int, error) { return write(p) }

func TestExportInterruptionsLeaveArchiveUsable(t *testing.T) {
	store, err := Open(t.TempDir(), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Write([]byte("record\n")); err != nil {
		t.Fatal(err)
	}
	if err := store.Export(t.Context(), nil); err == nil {
		t.Fatal("accepted missing destination")
	}
	for _, at := range []int{1, 2, 3} {
		writes := 0
		dst := exportWriter(func(p []byte) (int, error) {
			writes++
			if writes == at {
				return 0, io.ErrClosedPipe
			}
			return len(p), nil
		})
		if err := store.Export(t.Context(), dst); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("lost export error at write %d: %v", at, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dst := exportWriter(func(p []byte) (int, error) {
		if bytes.Contains(p, []byte("# --- ")) {
			cancel()
		}
		return len(p), nil
	})
	if err := store.Export(ctx, dst); !errors.Is(err, context.Canceled) {
		t.Fatalf("copy ignored cancellation: %v", err)
	}
	var result bytes.Buffer
	if err := store.Export(t.Context(), &result); err != nil || !strings.Contains(result.String(), "record\n") {
		t.Fatalf("export retry failed: %v", err)
	}
}

func TestUnavailableArchive(t *testing.T) {
	var s *Store
	var a *AsyncStore
	for _, w := range []io.Writer{s, a} {
		if n, err := w.Write([]byte("log")); err != nil || n != 3 {
			t.Errorf("write = %d, %v", n, err)
		}
	}
	if s.Export(t.Context(), io.Discard) == nil || a.Flush(t.Context()) == nil || a.Close(t.Context()) != nil {
		t.Fatal("incorrect disabled archive behavior")
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{" ", filepath.Join(file, "dir")} {
		if store, err := Open(path, DefaultOptions()); err == nil {
			store.Close()
			t.Fatalf("opened %q", path)
		}
	}
	broken := &Store{dir: file}
	if err := broken.Export(t.Context(), io.Discard); err == nil || !strings.Contains(err.Error(), "read application log directory") {
		t.Fatalf("export: %v", err)
	}
}

func TestExportSnapshotDisappears(t *testing.T) {
	s, err := Open(t.TempDir(), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	name := s.currentPath
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	dst := exportWriter(func(p []byte) (int, error) {
		if bytes.Contains(p, []byte("# --- ")) {
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
		}
		return len(p), nil
	})
	if err := s.Export(t.Context(), dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing snapshot: %v", err)
	}
}

func TestExportCanceledBeforeFirstFile(t *testing.T) {
	s, err := Open(t.TempDir(), DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Export(ctx, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatalf("export = %v", err)
	}
	if err := s.file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.rotateLocked(time.Now()); err == nil || !strings.Contains(err.Error(), "close rotated") {
		t.Fatalf("rotation = %v", err)
	}
	if _, err := s.Write([]byte("after rotation\n")); err != nil {
		t.Fatal(err)
	}
}
