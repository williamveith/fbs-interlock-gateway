package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicReplacementPreservesPreviousSafeState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	original := Config{Defaults: Defaults{SafeStateOnError: "off"}}
	if err := WriteAtomic(path, original); err != nil {
		t.Fatal(err)
	}
	next := Config{Defaults: Defaults{SafeStateOnError: "ON"}}
	if err := WriteAtomic(path, next); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]bool{path: true, path + ".bak": false} {
		cfg, err := Load(file)
		if err != nil || SafeOutput(cfg) != want {
			t.Fatalf("unexpected fallback in %s: %v", file, err)
		}
	}
	// Deny the next staging write and verify the active file remains readable.
	if err := os.Mkdir(path+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(path, original); err == nil {
		t.Fatal("write unexpectedly succeeded")
	}
	cfg, err := Load(path)
	if err != nil || !SafeOutput(cfg) {
		t.Fatalf("failed replacement damaged current file: %v", err)
	}
}

func TestEnabledToolValidationRejectsConflicts(t *testing.T) {
	for _, port := range []int{0, 8081} {
		cfg := Config{Tools: []Tool{validTool("A", 8081, true), validTool("B", port, true)}}
		if err := ValidateEnabledTools(cfg); err == nil {
			t.Fatalf("accepted enabled port %d", port)
		}
		cfg.Tools[1].Enabled = false
		if err := ValidateEnabledTools(cfg); err != nil {
			t.Fatalf("disabled row blocked startup: %v", err)
		}
	}
}
