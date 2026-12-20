package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadYAMLSizeBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	const suffix = "\ntools: []"
	// The closing bracket must be the last byte so truncation breaks the YAML.
	data := []byte("#" + strings.Repeat(" ", maxYAMLBytes-1-len(suffix)) + suffix)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("exactly 4 MiB: %v", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	const want = "expected a regular YAML file of at most 4 MiB"
	if _, err := Load(path); err == nil || err.Error() != want {
		t.Fatalf("expected file size rejection, got %v", err)
	}
}

func TestDecodeConfigMaxSwitchID(t *testing.T) {
	cfg, err := decodeConfig([]byte("tools: [{switch_id: 9007199254740991}]"), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Tools) != 1 || cfg.Tools[0].SwitchID != MaxSwitchID {
		t.Fatal("maximum switch ID was not preserved")
	}
}
