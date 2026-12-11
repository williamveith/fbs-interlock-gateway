package applog

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLogExportIgnoresSymlinks(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside-private.txt")
	const marker = "EXTERNAL_PRIVATE_FILE_SENTINEL"
	if err := os.WriteFile(outside, []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "logs")
	if err := os.Mkdir(dir, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "log-symlink.log")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	store, err := Open(dir, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var exported bytes.Buffer
	if err := store.Export(context.Background(), &exported); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(exported.Bytes(), []byte(marker)) {
		t.Fatal("log archive exported an external file through a symlink")
	}
}
