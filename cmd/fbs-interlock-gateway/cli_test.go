package main

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/configstore"
	"github.com/williamveith/fbs-interlock-gateway/internal/testutil"
)

// Capture the real file descriptor used by configuration export without
// risking a blocked pipe or sending an unredacted export to the test log.
func captureStdout(t *testing.T, run func()) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = saved; f.Close() }()
	run()
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestVersionDoesNotInitializeGateway(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(dbPathEnv, filepath.Join(dir, "gateway.sqlite3"))
	got := captureStdout(t, func() {
		if code := runCLI([]string{"fbs-interlock-gateway", "-version"}); code != 0 {
			t.Fatalf("version exit = %d", code)
		}
	})
	want := fmt.Sprintf("fbs-interlock-gateway version=%s commit=%s date=%s\n", version, commit, date)
	if got != want {
		t.Fatalf("unexpected version output %q", got)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("version had side effects: %v, %v", entries, err)
	}
}

func TestRuntimeDatabasePrecedence(t *testing.T) {
	dir := t.TempDir()
	yaml := filepath.Join(dir, "custom.yaml")
	t.Setenv(dbPathEnv, "  env.db  ")
	if got := resolveRuntimeDBPath("  flag.db ", yaml); got != "flag.db" {
		t.Fatalf("flag lost precedence: %q", got)
	}
	if got := resolveRuntimeDBPath(" ", yaml); got != "env.db" {
		t.Fatalf("environment lost precedence: %q", got)
	}
	t.Setenv(dbPathEnv, " ")
	if got := resolveRuntimeDBPath("", yaml); got != filepath.Join(dir, "gateway.sqlite3") {
		t.Fatalf("unexpected legacy fallback: %q", got)
	}
}

func TestConfigCommandRedactionAndPrivateExport(t *testing.T) {
	// Keep stray export files isolated even if stdout routing regresses.
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	db := filepath.Join(dir, "gateway.sqlite3")
	input := filepath.Join(dir, "input.yaml")
	mirror := filepath.Join(dir, "mirror.yaml")
	output := filepath.Join(dir, "private", "output.yaml")
	t.Setenv(dbPathEnv, db)
	const secret = "0123456789ABCDEFGHIJKLMNOPQRSTUV"
	data := `tools:
  - interlock_name: A
    ip: 192.0.2.10
    port: 8081
    switch_id: 0
    password: "` + secret + `"
  - interlock_name: B
    ip: 192.0.2.11
    port: 8082
    switch_id: 1
`
	if err := os.WriteFile(input, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	command := func(args ...string) {
		t.Helper()
		if err := runConfigCommand(args); err != nil {
			t.Fatal(err)
		}
	}
	summary := captureStdout(t, func() { command("import", "-input", input, "-mirror-config", mirror) })
	if !strings.Contains(summary, "Imported 2 tool(s)") || strings.Contains(summary, secret) {
		t.Fatal("incorrect or sensitive import summary")
	}
	redacted := captureStdout(t, func() { command("export", "-redact-secrets") })
	if strings.Contains(redacted, secret) || strings.Count(redacted, "REDACTED") != 1 {
		t.Fatal("expected only the stored password to be redacted")
	}

	// The redaction must leave the saved credentials and mirror intact.
	command("export", "-output", output)
	for _, path := range []string{mirror, output} {
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(cfg.Tools) != 2 || cfg.Tools[0].Password == nil || *cfg.Tools[0].Password != secret ||
			cfg.Tools[1].Password != nil || cfg.Defaults.TimeoutMS != 3000 {
			t.Fatal("incorrect saved configuration or credentials")
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(output)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("export permissions = %o", info.Mode().Perm())
		}
	}
	// A redacted export is for inspection. SQLite must reject it as a
	// replacement without destroying the original credentials.
	command("export", "-output", output, "-redact-secrets")
	if err := runConfigCommand([]string{"import", "-input", output}); err == nil {
		t.Fatal("accepted a redacted password")
	}
	command("export", "-output", output)
	restored, err := os.ReadFile(output)
	if err != nil || !bytes.Contains(restored, []byte(secret)) {
		t.Fatalf("failed import changed saved credentials: %v", err)
	}
}

func TestConfigCommandFailures(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(dbPathEnv, filepath.Join(dir, "empty.db"))
	invalid := filepath.Join(dir, "invalid.yaml")
	if err := os.WriteFile(invalid, []byte("tools: [{switch_id: 0}]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "usage:"},
		{[]string{"bogus"}, "unknown config command"},
		{[]string{"import"}, "requires -input"},
		{[]string{"import", "-input", filepath.Join(dir, "missing.yaml")}, "load import file"},
		{[]string{"import", "-input", invalid}, "invalid import file"},
		{[]string{"export", "-db", invalid}, "open configuration database"},
		{[]string{"export"}, "load configuration database"},
	} {
		err := runConfigCommand(tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("config %v: got %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestFailedExportCleansTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "existing")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateAtomic(target, []byte("sensitive")); err == nil {
		t.Fatal("replaced a directory with an export")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "existing" || !entries[0].IsDir() {
		t.Fatalf("failed export left temporary data or changed target: %v", err)
	}
}

func TestStartupFailureDrainsArchiveAndPreservesMigration(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "gateway.sqlite3")
	path := filepath.Join(dir, "legacy.yaml")
	// Lose a previously valid CA after migration. Failure at startup must
	// still drain the archive and preserve the authoritative database.
	identity := testutil.WriteTLSConfig(t, dir)
	const legacy = `defaults:
  shelly_tls:
    server_ca_file: server-ca.crt
    client_cert_file: gateway-client.crt
    client_key_file: gateway-client.key
tools: []
`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	initial, err := configstore.Open(db, configstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, migrated, migrationErr := loadOrMigrate(initial, path)
	if err := initial.Close(); err != nil || !migrated || migrationErr != nil {
		t.Fatalf("initial migration: %v, close: %v", migrationErr, err)
	}
	if err := os.Remove(identity.ServerCAFile); err != nil {
		t.Fatal(err)
	}
	var primary bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&primary)
	args := []string{"-db", db, "-config", path}
	if err := runGateway(args); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "initialize Shelly client") || strings.Contains(err.Error(), "close configuration database") {
		t.Fatalf("unexpected startup result: %v", err)
	}
	if log.Writer() != &primary {
		t.Fatal("startup failure did not restore primary writer")
	}
	files, err := os.ReadDir(filepath.Join(dir, "logs"))
	if err != nil || len(files) != 1 {
		t.Fatalf("missing startup log: %v", err)
	}
	archive, err := os.ReadFile(filepath.Join(dir, "logs", files[0].Name()))
	if err != nil || !bytes.Equal(archive, primary.Bytes()) || !bytes.Contains(archive, []byte("gateway exiting with error")) {
		t.Fatalf("incomplete shutdown diagnostics: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	store, err := configstore.Open(db, configstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg, migrated, err := loadOrMigrate(store, path)
	if err != nil || migrated || cfg.Defaults.ShellyTLS != identity {
		t.Fatalf("migration did not survive restart: %v", err)
	}
}

func TestStartupWithoutArchiveReportsMissingConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "logs"), []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	var primary bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&primary)
	t.Setenv(dbPathEnv, "")
	err := runGateway([]string{"-config", filepath.Join(dir, "missing.yaml")})
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "uninitialized") || !strings.Contains(primary.String(), "portable log archive disabled") {
		t.Fatalf("archive failure obscured startup diagnosis: %v", err)
	}
}

func TestFailedMigrationCanBeCorrected(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "gateway.sqlite3")
	path := filepath.Join(dir, "config.yaml")
	store, err := configstore.Open(db, configstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, tc := range []struct{ data, want string }{
		{"tools: [", "legacy config"},
		{"tools: [{}]", "invalid"},
		{"tool: []", "invalid"},
		{"tools: [{interlock_name: A, ip: 192.0.2.1, port: 8081}]", "switch_id"},
		{"tools: []\n---\ntools: []", "one YAML"},
		{"defaults: {shelly_tls: {server_ca_file: missing, client_cert_file: cert, client_key_file: key}}\ntools: []", "invalid Shelly TLS"},
		{"tools: [{interlock_name: A, ip: 192.0.2.1, port: 8081, switch_id: 0, password: short}]", "import legacy config"},
	} {
		if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, migrated, err := loadOrMigrate(store, path); err == nil || !strings.Contains(err.Error(), tc.want) || migrated {
			t.Fatalf("unexpected migration result: migrated=%v err=%v", migrated, err)
		}
		if _, err := store.Load(); !errors.Is(err, configstore.ErrUninitialized) {
			t.Fatalf("failed import initialized database: %v", err)
		}
	}
	if err := os.WriteFile(path, []byte("bind: 127.0.0.1\ntools: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if cfg, migrated, err := loadOrMigrate(store, path); err != nil || !migrated || cfg.Bind != "127.0.0.1" {
		t.Fatalf("corrected import did not recover: %v", err)
	}
}

func TestImportPreflightPreservesDatabaseAndMirrors(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "gateway.sqlite3")
	input := filepath.Join(dir, "input.yaml")
	mirror := filepath.Join(dir, "mirror.yaml")
	identity := testutil.WriteTLSConfig(t, dir)
	testutil.WriteTLSConfig(t, filepath.Join(dir, "other"))
	const tlsPaths = `defaults:
  shelly_tls:
    server_ca_file: server-ca.crt
    client_cert_file: gateway-client.crt
    client_key_file: gateway-client.key
`
	const original = tlsPaths + "tools: [{interlock_name: A, ip: fixture.test, protocol: https, port: 8081, switch_id: 2, enabled: true}]\n"
	importYAML := func(t *testing.T, data string) error {
		t.Helper()
		if err := os.WriteFile(input, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return runConfigImport([]string{"-db", db, "-input", input, "-mirror-config", mirror})
	}
	if err := os.WriteFile(mirror, []byte("tools: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := importYAML(t, original); err != nil {
		t.Fatal(err)
	}
	store, err := configstore.Open(db, configstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	before, err := store.Load()
	if err != nil || before.Defaults.ShellyTLS != identity || len(before.Tools) != 1 || before.Tools[0].SwitchID != 2 {
		t.Fatalf("valid import with relative TLS paths: %v", err)
	}
	read := func(t *testing.T, path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	saved, backup := read(t, mirror), read(t, mirror+".bak")
	for name, data := range map[string]string{
		"misspelled tools":   strings.Replace(original, "tools:", "tool:", 1),
		"missing ID":         strings.Replace(original, "switch_id: 2,", "", 1),
		"null ID":            strings.Replace(original, "switch_id: 2", "switch_id: null", 1),
		"multiple documents": "tools: []\n---\n" + original,
		"missing CA":         strings.Replace(tlsPaths, "server-ca.crt", "missing.crt", 1) + "tools: []",
		"malformed CA":       strings.Replace(original, "server-ca.crt", "gateway-client.key", 1),
		"mismatched key":     strings.Replace(original, "gateway-client.key", "other/gateway-client.key", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := importYAML(t, data); err == nil {
				t.Fatal("invalid import succeeded")
			}
			after, err := store.Load()
			if err != nil || !reflect.DeepEqual(before, after) || saved != read(t, mirror) || backup != read(t, mirror+".bak") {
				t.Fatalf("failed import changed persisted state: %v", err)
			}
		})
	}
	if err := importYAML(t, "tools: []\n"); err != nil {
		t.Fatalf("explicit empty fleet: %v", err)
	}
	if cfg, err := store.Load(); err != nil || len(cfg.Tools) != 0 {
		t.Fatalf("explicit empty fleet was not committed: %v", err)
	}
}

func TestConfigDispatchAndStorageErrors(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "db")
	input := filepath.Join(dir, "input.yaml")
	if err := os.WriteFile(input, []byte("tools: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if code := runCLI([]string{"gateway", "config", "import", "-input", input, "-db", db}); code != 0 {
		t.Fatalf("import exit %d", code)
	}
	if err := runConfigImport([]string{"-input", input, "-db", filepath.Join(input, "db")}); err == nil || !strings.Contains(err.Error(), "open configuration database") {
		t.Fatalf("import: %v", err)
	}
	if err := writePrivateAtomic(filepath.Join(input, "output"), nil); err == nil || !strings.Contains(err.Error(), "create output directory") {
		t.Fatalf("export: %v", err)
	}
	s, err := configstore.Open(db, configstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, imported, err := loadOrMigrate(s, input); err == nil || imported || !strings.Contains(err.Error(), "load configuration database") {
		t.Fatalf("imported=%v, error=%v", imported, err)
	}
}

func TestRejectUnknownCommandFlags(t *testing.T) {
	for name, run := range map[string]func([]string) error{"gateway": runGateway, "import": runConfigImport, "export": runConfigExport} {
		if err := run([]string{"-unknown"}); err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
