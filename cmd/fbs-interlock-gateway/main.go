package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/admin"
	"github.com/williamveith/fbs-interlock-gateway/internal/applog"
	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/configstore"
	"github.com/williamveith/fbs-interlock-gateway/internal/gateway"
	"github.com/williamveith/fbs-interlock-gateway/internal/updateauth"
	"gopkg.in/yaml.v3"
)

var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	os.Exit(runCLI(os.Args))
}

func runCLI(argv []string) int {
	if len(argv) > 1 && argv[1] == "verify-update-checksum" {
		checksum, err := updateauth.VerifyUpdateChecksumCommand(argv[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			return 1
		}
		fmt.Println(checksum)
		return 0
	}

	if len(argv) > 1 && argv[1] == "config" {
		if err := runConfigCommand(argv[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			return 1
		}
		return 0
	}

	if err := runGateway(argv[1:]); err != nil {
		log.Print(err)
		return 1
	}
	return 0
}

func runGateway(args []string) (runErr error) {
	defaults, err := defaultPaths()
	if err != nil {
		return err
	}

	flags := flag.NewFlagSet("fbs-interlock-gateway", flag.ContinueOnError)
	dbPath := flags.String("db", "", "path to authoritative SQLite configuration database")
	configPath := flags.String("config", defaults.yaml, "legacy config.yaml import path and generated rollback mirror")
	showVersion := flags.Bool("version", false, "print version and exit")
	const adminAddr = "127.0.0.1:18090"
	if err := flags.Parse(args); err != nil {
		return err
	}

	if *showVersion {
		fmt.Printf("fbs-interlock-gateway version=%s commit=%s date=%s\n", version, commit, date)
		return nil
	}

	resolvedDBPath := resolveRuntimeDBPath(*dbPath, *configPath)

	var asyncArchive *applog.AsyncStore
	logStore, err := applog.Open(
		filepath.Join(filepath.Dir(resolvedDBPath), "logs"),
		applog.DefaultOptions(),
	)
	if err != nil {
		log.Printf("warning: portable log archive disabled: %v", err)
	} else {
		asyncArchive = applog.NewAsyncStore(logStore)
		previousLogWriter := log.Writer()
		log.SetOutput(io.MultiWriter(previousLogWriter, asyncArchive))
		defer func() {
			if runErr != nil {
				log.Printf("gateway exiting with error: %v", runErr)
			}
			log.SetOutput(previousLogWriter)
			drainArchive(asyncArchive.Close, os.Stderr)
		}()
	}

	store, err := configstore.Open(resolvedDBPath, configstore.Options{MirrorPath: *configPath})
	if err != nil {
		return fmt.Errorf("open configuration database %q: %w", resolvedDBPath, err)
	}
	// Gateway.Run joins the HTTP servers before these defers run. Close
	// SQLite while the archive is still accepting shutdown diagnostics.
	defer func() {
		if err := store.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close configuration database: %w", err))
		}
	}()

	cfg, migrated, err := loadOrMigrate(store, *configPath)
	if err != nil {
		return err
	}
	if migrated {
		log.Printf("imported legacy YAML configuration %s into SQLite database %s; SQLite is now authoritative", *configPath, store.Path())
	}

	log.Printf(
		"fbs-interlock-gateway version=%s commit=%s date=%s db=%s legacy_config=%s",
		version,
		commit,
		date,
		store.Path(),
		*configPath,
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := gateway.NewWithStore(cfg, store, adminAddr)
	app.SetLogExporter(archiveExporter(asyncArchive))

	stopHealth := applog.StartHealthLog(asyncArchive)
	defer stopHealth()
	return app.RunVersion(ctx, version)
}

// Keep the interface nil when the archive could not be opened.
func archiveExporter(archive *applog.AsyncStore) admin.LogExporter {
	if archive == nil {
		return nil
	}
	return archive
}

func drainArchive(closeArchive func(context.Context) error, warnings io.Writer) {
	drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if closeErr := closeArchive(drainCtx); closeErr != nil {
		fmt.Fprintf(warnings, "WARNING: close portable log archive: %v\n", closeErr)
	}
}

func loadOrMigrate(store *configstore.Store, legacyConfigPath string) (config.Config, bool, error) {
	cfg, err := store.Load()
	if err == nil {
		return cfg, false, nil
	}
	if !errors.Is(err, configstore.ErrUninitialized) {
		return config.Config{}, false, fmt.Errorf("load configuration database %q: %w", store.Path(), err)
	}

	legacyCfg, err := config.Load(legacyConfigPath)
	if err != nil {
		return config.Config{}, false, fmt.Errorf(
			"configuration database %q is uninitialized and legacy config %q could not be loaded: %w",
			store.Path(),
			legacyConfigPath,
			err,
		)
	}
	config.ApplyDefaults(&legacyCfg)
	if err := gateway.ValidateForSave(legacyCfg); err != nil {
		return config.Config{}, false, fmt.Errorf("legacy config %q is invalid: %w", legacyConfigPath, err)
	}

	// Do not rewrite the human-authored legacy YAML during first migration. It
	// remains an immediate rollback source. Subsequent Admin saves generate a
	// compatibility mirror and move the prior YAML to config.yaml.bak.
	if err := store.Initialize(legacyCfg); err != nil {
		return config.Config{}, false, fmt.Errorf("import legacy config into SQLite: %w", err)
	}

	cfg, err = store.Load()
	if err != nil {
		return config.Config{}, false, fmt.Errorf("reload imported SQLite configuration: %w", err)
	}
	return cfg, true, nil
}

type paths struct {
	db   string
	yaml string
}

const dbPathEnv = "FBS_GATEWAY_DB_PATH"

func resolveRuntimeDBPath(flagValue, configPath string) string {
	if value := strings.TrimSpace(flagValue); value != "" {
		return value
	}
	if value := strings.TrimSpace(os.Getenv(dbPathEnv)); value != "" {
		return value
	}

	return filepath.Join(filepath.Dir(configPath), "gateway.sqlite3")
}

func defaultPaths() (paths, error) {
	exePath, err := os.Executable()
	if err != nil {
		return paths{}, fmt.Errorf("get executable path: %w", err)
	}
	dir := filepath.Dir(exePath)
	dbPath := strings.TrimSpace(os.Getenv(dbPathEnv))
	if dbPath == "" {
		dbPath = filepath.Join(dir, "gateway.sqlite3")
	}
	return paths{
		db:   dbPath,
		yaml: filepath.Join(dir, "config.yaml"),
	}, nil
}

func runConfigCommand(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: fbs-interlock-gateway config <export|import> [flags]")
	}

	switch args[0] {
	case "export":
		return runConfigExport(args[1:])
	case "import":
		return runConfigImport(args[1:])
	default:
		return fmt.Errorf("unknown config command %q; expected export or import", args[0])
	}
}

func runConfigExport(args []string) error {
	defaults, err := defaultPaths()
	if err != nil {
		return err
	}

	flags := flag.NewFlagSet("config export", flag.ContinueOnError)
	dbPath := flags.String("db", defaults.db, "path to SQLite configuration database")
	output := flags.String("output", "-", "output YAML path, or - for stdout")
	redactSecrets := flags.Bool("redact-secrets", false, "replace stored passwords in the export")
	if err := flags.Parse(args); err != nil {
		return err
	}

	store, err := configstore.Open(*dbPath, configstore.Options{})
	if err != nil {
		return fmt.Errorf("open configuration database: %w", err)
	}
	defer store.Close()

	cfg, err := store.Load()
	if err != nil {
		return fmt.Errorf("load configuration database: %w", err)
	}
	if *redactSecrets {
		redactConfigSecrets(&cfg)
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal YAML export: %w", err)
	}
	data = append([]byte("# Exported from the authoritative SQLite configuration database.\n"), data...)

	if *output == "-" {
		_, err := os.Stdout.Write(data)
		return err
	}
	return writePrivateAtomic(*output, data)
}

func runConfigImport(args []string) error {
	defaults, err := defaultPaths()
	if err != nil {
		return err
	}

	flags := flag.NewFlagSet("config import", flag.ContinueOnError)
	dbPath := flags.String("db", defaults.db, "path to SQLite configuration database")
	input := flags.String("input", "", "YAML configuration to import")
	mirrorPath := flags.String("mirror-config", "", "optional generated YAML compatibility mirror path")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*input) == "" {
		return errors.New("config import requires -input <config.yaml>")
	}

	cfg, err := config.Load(*input)
	if err != nil {
		return fmt.Errorf("load import file %q: %w", *input, err)
	}
	config.ApplyDefaults(&cfg)
	if err := gateway.ValidateForSave(cfg); err != nil {
		return fmt.Errorf("invalid import file %q: %w", *input, err)
	}

	store, err := configstore.Open(*dbPath, configstore.Options{MirrorPath: *mirrorPath})
	if err != nil {
		return fmt.Errorf("open configuration database: %w", err)
	}
	defer store.Close()

	if err := store.Replace(cfg); err != nil {
		return fmt.Errorf("import configuration: %w", err)
	}
	fmt.Printf("Imported %d tool(s) into %s\n", len(cfg.Tools), store.Path())
	return nil
}

func redactConfigSecrets(cfg *config.Config) {
	for index := range cfg.Tools {
		if cfg.Tools[index].Password != nil {
			redacted := "REDACTED"
			cfg.Tools[index].Password = &redacted
		}
	}
}

func writePrivateAtomic(path string, data []byte) error {
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve output path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absolutePath), 0750); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}

	tempFile, err := os.CreateTemp(filepath.Dir(absolutePath), ".config-export.*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary export: %w", err)
	}
	tempPath := tempFile.Name()
	defer func() { _ = os.Remove(tempPath) }()

	if err := tempFile.Chmod(0600); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("chmod temporary export: %w", err)
	}
	if _, err := tempFile.Write(data); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("write temporary export: %w", err)
	}
	if err := tempFile.Sync(); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("sync temporary export: %w", err)
	}
	if err := tempFile.Close(); err != nil {
		return fmt.Errorf("close temporary export: %w", err)
	}
	if err := os.Rename(tempPath, absolutePath); err != nil {
		return fmt.Errorf("replace export file: %w", err)
	}
	return nil
}
