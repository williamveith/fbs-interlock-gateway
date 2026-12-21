package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/applog"
)

func TestCLIDispatchFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"default", nil, "open configuration database"},
		{"config", []string{"config"}, "ERROR: usage: fbs-interlock-gateway config"},
		{"verify", []string{"verify-update-checksum"}, "ERROR: --checksum is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			// Force default startup to stop before any network listeners can open.
			block := filepath.Join(dir, "file")
			if err := os.WriteFile(block, nil, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv(dbPathEnv, filepath.Join(block, "db"))
			f, err := os.CreateTemp(dir, "stderr")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			saved := os.Stderr
			defer func() { os.Stderr = saved }()
			os.Stderr = f
			defer log.SetOutput(log.Writer())
			log.SetOutput(f)
			code := runCLI(append([]string{"gateway"}, tc.args...))
			out, err := os.ReadFile(f.Name())
			if err != nil || code != 1 || !strings.Contains(string(out), tc.want) {
				t.Fatalf("exit %d, stderr %q, read error %v", code, out, err)
			}
		})
	}
}

func TestArchiveExporterPresence(t *testing.T) {
	a := new(applog.AsyncStore)
	if archiveExporter(nil) != nil || archiveExporter(a) != a {
		t.Fatal("archive availability not preserved")
	}
}

func TestArchiveDrainDeadlineAndWarning(t *testing.T) {
	for _, failure := range []error{nil, errors.New("flush failed")} {
		var out bytes.Buffer
		start := time.Now()
		drainArchive(func(ctx context.Context) error {
			deadline, ok := ctx.Deadline()
			if !ok || deadline.Before(start.Add(5*time.Second)) || deadline.After(time.Now().Add(5*time.Second)) {
				t.Fatal("expected a five-second shutdown deadline")
			}
			return failure
		}, &out)
		want := ""
		if failure != nil {
			want = "WARNING: close portable log archive: flush failed\n"
		}
		if out.String() != want {
			t.Fatalf("got %q, want %q", out.String(), want)
		}
	}
}
