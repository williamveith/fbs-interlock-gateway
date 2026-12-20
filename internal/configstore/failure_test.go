package configstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDatabasePathErrors(t *testing.T) {
	if (*Store)(nil).Path() != "" {
		t.Fatal("nil store has a path")
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"  ", filepath.Join(file, "database")} {
		if s, err := Open(path, Options{}); s != nil || err == nil {
			t.Fatalf("Open(%q) = %v, %v", path, s, err)
		}
	}
	if err := writeGeneratedMirror(filepath.Join(file, "mirror"), testConfig()); err == nil || !strings.Contains(err.Error(), "create mirror directory") {
		t.Fatalf("mirror = %v", err)
	}
}

func TestClosedDatabaseOperations(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	_, read := s.Load()
	for want, err := range map[string]error{
		"read sqlite schema version": s.migrate(),
		"run sqlite quick_check":     s.QuickCheck(),
		"begin configuration read":   read,
		"begin config transaction":   s.Replace(testConfig()),
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestDatabaseSchemaFailures(t *testing.T) {
	for _, tc := range []struct{ name, ddl, load, save string }{
		{"settings", "DROP TABLE gateway_settings", "load gateway settings", ""},
		{"tools", "DROP TABLE tools", "query tools", "load existing tool identities"},
		{"bad port", "DROP TABLE tools; CREATE VIEW tools AS SELECT 1 AS id, 0 AS sort_order,'A' AS interlock_name,'192.0.2.1' AS ip,'http' AS protocol,'bad' AS port,0 AS switch_id,NULL AS username,NULL AS password,1 AS enabled,'now' AS created_at", "scan tool", "scan existing tool identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Open(filepath.Join(t.TempDir(), "db"), Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.Initialize(testConfig()); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(tc.ddl); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), tc.load) {
				t.Fatalf("Load = %v", err)
			}
			if tc.save != "" {
				if err := s.Replace(testConfig()); err == nil || !strings.Contains(err.Error(), tc.save) {
					t.Fatalf("Replace = %v", err)
				}
				if err := s.QuickCheck(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestMigrationConflictRollsBack(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.Exec("DROP TABLE gateway_settings; PRAGMA user_version=0"); err != nil {
		t.Fatal(err)
	}
	if err := s.migrate(); err == nil || !strings.Contains(err.Error(), "create sqlite schema") {
		t.Fatalf("migration = %v", err)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='gateway_settings'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("partial migration: %d, %v", n, err)
	}
}

func TestDeferredConstraintPreventsMirrorPublication(t *testing.T) {
	dir := t.TempDir()
	mirror := filepath.Join(dir, "mirror.yaml")
	s, err := Open(filepath.Join(dir, "db"), Options{MirrorPath: mirror})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Initialize(testConfig()); err != nil {
		t.Fatal(err)
	}
	_, err = s.db.Exec(`CREATE TABLE pending (ref INTEGER REFERENCES tools(id) DEFERRABLE INITIALLY DEFERRED);
 CREATE TRIGGER invalid_reference AFTER INSERT ON tools BEGIN INSERT INTO pending VALUES(-1); END;`)
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.Bind = "127.0.0.1"
	if err := s.Replace(cfg); err == nil || !strings.Contains(err.Error(), "commit config transaction") {
		t.Fatalf("replace: %v", err)
	}
	if _, err := os.Stat(mirror); !os.IsNotExist(err) {
		t.Fatalf("unexpected mirror: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(filepath.Join(dir, "db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.Load()
	if err != nil || got.Bind != testConfig().Bind {
		t.Fatalf("persisted bind = %q, err = %v", got.Bind, err)
	}
}
