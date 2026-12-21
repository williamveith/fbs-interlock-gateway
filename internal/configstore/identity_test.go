package configstore

import (
	"bytes"
	"log"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloseEmptyAndOpenStore(t *testing.T) {
	for _, s := range []*Store{nil, {}} {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(filepath.Join(t.TempDir(), "db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s.db.Ping() == nil {
		t.Fatal("database still open after Close")
	}
}

func TestReplaceAllocatesDistinctIDsForCaseVariants(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg := testConfig()
	first := cfg.Tools[0]
	cfg.Tools = cfg.Tools[:1]
	if err := s.Initialize(cfg); err != nil {
		t.Fatal(err)
	}
	original := toolID(t, s, first.InterlockName)
	// SQLite allows names differing only by case. Only one can inherit the old ID.
	second, third := first, first
	second.InterlockName = strings.ToLower(first.InterlockName)
	second.IP, second.Port = "192.0.2.42", 8082
	third.InterlockName, third.IP, third.Port = "OTHER", "192.0.2.43", 8083
	cfg.Tools = append(cfg.Tools, second, third)
	if err := s.Replace(cfg); err != nil {
		t.Fatal(err)
	}
	for i, tool := range cfg.Tools {
		if got, want := toolID(t, s, tool.InterlockName), original+int64(i); got != want {
			t.Errorf("%s ID = %d, want %d", tool.InterlockName, got, want)
		}
	}
}

func TestReplaceReportsOnlyFailedMirror(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "db"), Options{MirrorPath: filepath.Join(dir, "mirror.yaml")})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var buf bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&buf)
	cfg := testConfig()
	if err := s.Replace(cfg); err != nil {
		t.Fatal(err)
	}
	const warning = "compatibility YAML mirror could not be written"
	if strings.Contains(buf.String(), warning) {
		t.Fatalf("unexpected warning: %s", buf.String())
	}
	buf.Reset()
	s.mirrorPath = dir
	cfg.Tools[0].InterlockName = "CHANGED"
	if err := s.Replace(cfg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), warning) {
		t.Fatal("missing mirror failure warning")
	}
	got, err := s.Load()
	if err != nil || len(got.Tools) == 0 || got.Tools[0].InterlockName != "CHANGED" {
		t.Fatalf("mirror failure lost committed change: %v", err)
	}
}
