package configstore

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

const maxConfigStoreFuzzInput = 1024

// FuzzConfigStoreTransactions exercises changing tool names, ports, order and
// other configuration fields, checking that valid replacements always commit,
// that stable names retain IDs, and that invalid updates never partially commit.
// Each input gets its own private in-memory SQLite database. The same
// assertions can also be fuzzed on disk with FuzzDiskBackedConfigStoreTransactions.
func FuzzConfigStoreTransactions(f *testing.F) {
	for _, seed := range configStoreTransactionSeeds() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maxConfigStoreFuzzInput {
			t.Skip()
		}
		store, err := openSQLiteStore(":memory:", Options{})
		if err != nil {
			t.Fatalf("open in-memory store: %v", err)
		}
		defer func() {
			if err := store.Close(); err != nil {
				t.Errorf("close in-memory store: %v", err)
			}
		}()

		checkConfigStoreTransactions(t, store, data)
	})
}

func configStoreTransactionSeeds() [][]byte {
	return [][]byte{
		{0, 0, 0, 0, 0},
		{1, 1, 1, 1, 1},
		{2, 3, 4, 5, 6},
		{255, 255, 255, 255, 255},
	}
}

// FuzzDiskBackedConfigStoreTransactions preserves the original disk-backed
// fuzz campaign as an opt-in target. Normal go test runs replay its seeds.
func FuzzDiskBackedConfigStoreTransactions(f *testing.F) {
	for _, seed := range configStoreTransactionSeeds() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maxConfigStoreFuzzInput {
			t.Skip()
		}
		store, err := Open(filepath.Join(t.TempDir(), "gateway.sqlite3"), Options{})
		if err != nil {
			t.Fatalf("open disk store: %v", err)
		}
		defer func() {
			if err := store.Close(); err != nil {
				t.Errorf("close disk store: %v", err)
			}
		}()

		checkConfigStoreTransactions(t, store, data)
	})
}

func checkConfigStoreTransactions(t *testing.T, store *Store, data []byte) {
	t.Helper()
	var flags [5]byte
	copy(flags[:], data)

	original := testConfig()
	if err := store.Initialize(original); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	originalA := toolID(t, store, original.Tools[0].InterlockName)
	originalB := toolID(t, store, original.Tools[1].InterlockName)

	// Crucial identity collision: one tool moves to a different port while
	// a new tool claims its old port. Include permutations of row order.
	movedA := original.Tools[0]
	movedA.Port = 8083 + int(flags[0]%4)
	movedA.IP = fmt.Sprintf("192.0.2.%d", 100+int(flags[1]%30))
	movedA.SwitchID = int(flags[2] % 3)
	newTool := original.Tools[0]
	newTool.InterlockName = "EQU-FUZZ-NEW"
	newTool.IP = "198.51.100.3"
	newTool.Port = 8081
	newTool.Protocol = "http"
	newTool.Username = nil
	newTool.Password = nil
	newTool.Enabled = flags[2]&1 != 0
	keptB := original.Tools[1]
	keptB.SwitchID = int(flags[3] % 3)

	updated := original
	updated.Defaults.TimeoutMS = 1000 + int(flags[4])*10
	if flags[4]&1 != 0 {
		updated.Defaults.SafeStateOnError = "on"
	}
	updated.Tools = []config.Tool{newTool, movedA, keptB}
	if flags[3]&1 != 0 {
		updated.Tools[0], updated.Tools[1] = updated.Tools[1], updated.Tools[0]
	}
	if flags[3]&2 != 0 {
		updated.Tools[1], updated.Tools[2] = updated.Tools[2], updated.Tools[1]
	}

	if err := config.Validate(updated); err != nil {
		t.Fatalf("generated update should be valid: %v; config=%#v", err, updated)
	}
	if err := store.Replace(updated); err != nil {
		t.Fatalf("valid replacement failed: %v; config=%#v", err, updated)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("load after replace: %v", err)
	}
	if !reflect.DeepEqual(loaded, updated) {
		t.Fatalf("round trip changed config: got %#v, want %#v", loaded, updated)
	}
	if got := toolID(t, store, original.Tools[0].InterlockName); got != originalA {
		t.Fatalf("moved tool A lost stable ID: got=%d want=%d", got, originalA)
	}
	if got := toolID(t, store, original.Tools[1].InterlockName); got != originalB {
		t.Fatalf("retained tool B lost stable ID: got=%d want=%d", got, originalB)
	}
	newID := toolID(t, store, newTool.InterlockName)
	if newID == originalA || newID == originalB {
		t.Fatalf("new tool stole existing ID %d", newID)
	}

	// Invalid updates must not change ANY committed configuration fields.
	invalid := config.Clone(updated)
	invalid.Tools[1].Port = invalid.Tools[0].Port
	if err := store.Replace(invalid); err == nil {
		t.Fatal("duplicate port was accepted")
	}
	preserved, err := store.Load()
	if err != nil || !reflect.DeepEqual(preserved, updated) {
		t.Fatalf("invalid update modified committed data: got=%#v err=%v", preserved, err)
	}
	if err := store.QuickCheck(); err != nil {
		t.Fatalf("database integrity check: %v", err)
	}
}
