package gateway

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/admin"
	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/configstore"
	"github.com/williamveith/fbs-interlock-gateway/internal/testutil"
)

type saveFunc func(config.Config) error

func (f saveFunc) Replace(cfg config.Config) error { return f(cfg) }

func TestConcurrentSavesUseLatestSnapshot(t *testing.T) {
	dir := t.TempDir()
	mirror := filepath.Join(dir, "config.yaml")
	db, err := configstore.Open(filepath.Join(dir, "gateway.sqlite3"), configstore.Options{MirrorPath: mirror})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	initial := testConfig("off")
	initial.Tools[0].Protocol = "http"
	if err := db.Initialize(initial); err != nil {
		t.Fatal(err)
	}

	// Hold the first writer after committing SQLite and writing YAML, just
	// before the gateway publishes the new password to snapshot readers.
	committed := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	g := NewWithStore(initial, saveFunc(func(cfg config.Config) error {
		if err := db.Replace(cfg); err != nil {
			return err
		}
		if cfg.Tools[0].Port == 8081 {
			close(committed)
			<-release
		}
		return nil
	}), "")
	_, original := g.EditorSnapshot()
	first := config.Clone(initial)
	password := "0123456789ABCDEF0123456789ABCDEF"
	first.Tools[0].Password = &password
	done := make(chan error, 2)
	go func() { done <- g.UpdateConfig(first) }()
	select {
	case <-committed:
	case err := <-done:
		t.Fatalf("save returned early: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("save never reached publication barrier")
	}
	if g.saveMu.TryLock() {
		g.saveMu.Unlock()
		t.Fatal("direct replacement released the writer lock before publication")
	}
	started := make(chan struct{})
	go func() {
		close(started)
		// An older client omits both the revision and a replacement password.
		_, err := g.EditConfig(t.Context(), "", func(cfg config.Config) config.Config {
			cfg.Tools[0].Port = 8082
			return cfg
		})
		done <- err
	}()
	<-started
	read := make(chan bool, 1)
	go func() {
		snapshot, revision := g.EditorSnapshot()
		read <- revision == original && reflect.DeepEqual(snapshot, initial)
	}()
	select {
	case ok := <-read:
		if !ok {
			t.Fatal("reader saw a partially published save")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("snapshot blocked on persistence")
	}
	unblock()
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("writer did not finish")
		}
	}
	expected := config.Clone(first)
	expected.Tools[0].Port = 8082
	stored, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	yaml, err := config.Load(mirror)
	if err != nil {
		t.Fatal(err)
	}
	current, revision := g.EditorSnapshot()
	if revision == original || !reflect.DeepEqual(current, expected) || !reflect.DeepEqual(stored, expected) || !reflect.DeepEqual(yaml, expected) {
		t.Fatal("SQLite, YAML and editor must all contain the new port and rotated password")
	}
}

func TestOnlyOneEditorCanSaveEachRevision(t *testing.T) {
	g := New(testConfig("off"), filepath.Join(t.TempDir(), "config.yaml"), "")
	_, version := g.EditorSnapshot()
	if version == "" {
		t.Fatal("missing startup revision")
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, port := range []int{8082, 8083} {
		go func() {
			<-start
			_, err := g.EditConfig(t.Context(), version, func(cfg config.Config) config.Config {
				cfg.Tools[0].Port = port
				return cfg
			})
			results <- err
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, admin.ErrConfigConflict) {
		t.Fatalf("expected one commit and one conflict, got %v and %v", a, b)
	}
	_, after := g.EditorSnapshot()
	if after == version {
		t.Fatal("successful save retained the old revision")
	}
}

func TestFailedEditKeepsRevision(t *testing.T) {
	failed := errors.New("write failed")
	g := NewWithStore(testConfig("off"), saveFunc(func(config.Config) error { return failed }), "")
	before, version := g.EditorSnapshot()
	edit := func(cfg config.Config) config.Config { cfg.Tools[0].Port = 8082; return cfg }
	if _, err := g.EditConfig(t.Context(), version, edit); !errors.Is(err, failed) {
		t.Fatalf("expected persistence failure, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := g.EditConfig(ctx, version, edit); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	after, revision := g.EditorSnapshot()
	if !reflect.DeepEqual(before, after) || revision != version {
		t.Fatal("failed edit advanced the snapshot or revision")
	}
}

func TestValidateTLSBeforePersistence(t *testing.T) {
	valid := testutil.WriteTLSConfig(t, t.TempDir())
	saves := 0
	g := NewWithStore(testConfig("off"), saveFunc(func(config.Config) error { saves++; return nil }), "")
	_, before := g.EditorSnapshot()
	badKey := testutil.WriteTLSConfig(t, t.TempDir()).ClientKeyFile
	for _, change := range []func(*config.ShellyTLSConfig){
		func(c *config.ShellyTLSConfig) { c.ServerCAFile = "" },
		func(c *config.ShellyTLSConfig) { c.ClientKeyFile = badKey },
		func(c *config.ShellyTLSConfig) { c.ClientCertFile = c.ClientKeyFile },
		func(c *config.ShellyTLSConfig) { c.ServerCAFile = c.ClientKeyFile },
		func(c *config.ShellyTLSConfig) { c.ClientKeyFile = t.TempDir() },
		func(c *config.ShellyTLSConfig) { c.ClientCertFile = filepath.Join(t.TempDir(), "missing") },
	} {
		cfg := testConfig("on")
		cfg.Defaults.ShellyTLS = valid
		change(&cfg.Defaults.ShellyTLS)
		if err := g.UpdateConfig(cfg); err == nil {
			t.Fatal("accepted invalid TLS configuration")
		}
		if _, after := g.EditorSnapshot(); after != before || saves != 0 || g.RestartRequired() {
			t.Fatal("rejected TLS edit changed persisted state")
		}
	}
	cfg := testConfig("on")
	cfg.Defaults.ShellyTLS = valid
	cfg.Tools[0].Protocol = "https"
	if err := g.UpdateConfig(cfg); err != nil || saves != 1 {
		t.Fatalf("valid TLS save: %v, calls=%d", err, saves)
	}
}
