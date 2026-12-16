package configstore

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func TestReplaceRollsBackMidTransaction(t *testing.T) {
	for _, stage := range []string{"UPDATE ON gateway_settings", "DELETE ON tools", "INSERT ON tools WHEN NEW.sort_order=1"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			mirror := filepath.Join(dir, "config.yaml")
			store, err := Open(filepath.Join(dir, "gateway.sqlite3"), Options{MirrorPath: mirror})
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			original := testConfig()
			if err := store.Replace(original); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(mirror)
			if err != nil {
				t.Fatal(err)
			}
			// Abort inside the transaction, after application validation has passed.
			if _, err := store.db.Exec("CREATE TEMP TRIGGER fail_save BEFORE " + stage + " BEGIN SELECT RAISE(ABORT, 'injected failure'); END"); err != nil {
				t.Fatal(err)
			}
			next := config.Clone(original)
			next.Defaults.TimeoutMS++
			next.Tools[0].IP = "192.0.2.120"
			if err := store.Replace(next); err == nil || !strings.Contains(err.Error(), "injected failure") {
				t.Fatalf("unexpected result: %v", err)
			}
			got, err := store.Load()
			if err != nil || !reflect.DeepEqual(got, original) {
				t.Fatalf("partial configuration committed: %v", err)
			}
			after, err := os.ReadFile(mirror)
			if err != nil || !bytes.Equal(after, before) {
				t.Fatalf("mirror changed on rollback: %v", err)
			}
			if _, err := store.db.Exec("DROP TRIGGER fail_save"); err != nil {
				t.Fatal(err)
			}
			if err := store.Replace(next); err != nil {
				t.Fatalf("retry after rollback: %v", err)
			}
		})
	}
}

func TestMirrorFailureKeepsCommittedConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.sqlite3")
	mirror := filepath.Join(dir, "config.yaml")
	// Refuse backup creation without depending on the permissions of the test user.
	if err := os.Mkdir(mirror+".bak", 0700); err != nil {
		t.Fatal(err)
	}
	const old = "original mirror\n"
	if err := os.WriteFile(mirror, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path, Options{MirrorPath: mirror})
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	if err := store.Replace(cfg); err != nil {
		store.Close()
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(mirror)
	if err != nil || string(got) != old {
		t.Fatal("failed backup damaged original mirror")
	}
	reopened, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	saved, err := reopened.Load()
	if err != nil || !reflect.DeepEqual(saved, cfg) {
		t.Fatalf("commit lost on reopen: %v", err)
	}
}

func TestInvalidDatabaseIsNotAnEmptyConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.sqlite3")
	if err := os.WriteFile(path, []byte("not a SQLite database"), 0600); err != nil {
		t.Fatal(err)
	}
	if store, err := Open(path, Options{}); err == nil {
		store.Close()
		t.Fatal("opened invalid database")
	}
	store, err := Open(filepath.Join(dir, "valid.db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Initialize(testConfig()); err != nil {
		t.Fatal(err)
	}
	// SQLite can store this value, but the HTTPS configuration is incomplete.
	if _, err := store.db.Exec("UPDATE gateway_settings SET server_ca_file = ''"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("invalid HTTPS configuration accepted: %v", err)
	}
}
