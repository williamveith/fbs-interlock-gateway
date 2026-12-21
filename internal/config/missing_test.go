package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingPath(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load = %v", err)
	}
}
