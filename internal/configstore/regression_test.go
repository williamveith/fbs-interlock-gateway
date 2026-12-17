package configstore

import (
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func TestLoadUsesOneSnapshotDuringReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.sqlite3")
	open := func() *Store {
		t.Helper()
		store, err := Open(path, Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		return store
	}
	reader, writer := open(), open()
	// The settings and tool tables must always agree, even if a separate
	// connection replaces both while Load is in progress.
	first := testConfig()
	second := config.Clone(first)
	second.Defaults.TimeoutMS++
	second.Tools[0].SwitchID++
	if err := writer.Initialize(first); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 24 {
			cfg := second
			if i%2 != 0 {
				cfg = first
			}
			if err := writer.Replace(cfg); err != nil {
				t.Errorf("replace: %v", err)
				return
			}
		}
	})
	defer wg.Wait()
	for range 100 {
		got, err := reader.Load()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, first) && !reflect.DeepEqual(got, second) {
			t.Fatal("settings and tools came from different transactions")
		}
	}
}

func TestReplaceReservesNameIdentityBeforePortFallback(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "gateway.sqlite3"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	original := testConfig()
	if err := store.Initialize(original); err != nil {
		t.Fatal(err)
	}
	idA := toolID(t, store, original.Tools[0].InterlockName)
	idB := toolID(t, store, original.Tools[1].InterlockName)

	newTool := original.Tools[0]
	newTool.InterlockName = "EQU-NEW-01"
	newTool.IP = "192.0.2.111"
	movedA := original.Tools[0]
	movedA.Port = 8083
	movedA.IP = "192.0.2.112"
	original.Tools = append([]config.Tool{newTool, movedA}, original.Tools[1])

	if err := store.Replace(original); err != nil {
		t.Fatalf("valid replacement failed: %v", err)
	}
	if got := toolID(t, store, movedA.InterlockName); got != idA {
		t.Fatalf("moved tool ID=%d, want %d", got, idA)
	}
	if got := toolID(t, store, original.Tools[2].InterlockName); got != idB {
		t.Fatalf("retained tool ID=%d, want %d", got, idB)
	}
	if got := toolID(t, store, newTool.InterlockName); got == idA || got == idB {
		t.Fatalf("new tool reused existing ID %d", got)
	}
}
