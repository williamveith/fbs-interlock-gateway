package gateway

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/admin"
	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/fbs"
	"github.com/williamveith/fbs-interlock-gateway/internal/httpserver"
	"github.com/williamveith/fbs-interlock-gateway/internal/shelly"
	"github.com/williamveith/fbs-interlock-gateway/internal/status"
)

type ConfigPersistence interface {
	Replace(config.Config) error
}

type fileConfigPersistence struct {
	path string
}

func (p fileConfigPersistence) Replace(cfg config.Config) error {
	return config.WriteAtomic(p.path, cfg)
}

type Gateway struct {
	mu sync.RWMutex

	// active is immutable for this gateway's lifetime. A successful save
	// supplies the editor and the next process, never the running listeners.
	active   config.Config
	saved    *config.Config
	saveMu   sync.Mutex
	revision string

	persistence ConfigPersistence

	adminAddr string

	logExporter admin.LogExporter

	shelly *shelly.Client

	statusStore *status.Store

	initErr error
}

func New(
	cfg config.Config,
	configPath string,
	adminAddr string,
) *Gateway {
	return NewWithStore(cfg, fileConfigPersistence{path: configPath}, adminAddr)
}

func NewWithStore(
	cfg config.Config,
	persistence ConfigPersistence,
	adminAddr string,
) *Gateway {
	config.ApplyDefaults(&cfg)

	cfg = config.Clone(cfg)

	shellyClient, err := shelly.NewClientWithTLS(
		time.Duration(cfg.Defaults.TimeoutMS)*time.Millisecond,
		cfg.Defaults.ShellyTLS,
	)

	return &Gateway{
		revision:    rand.Text(),
		active:      cfg,
		persistence: persistence,
		adminAddr:   adminAddr,
		shelly:      shellyClient,
		statusStore: status.New(cfg, config.SafeOutput(cfg)),
		initErr:     err,
	}
}

func (g *Gateway) SetLogExporter(exporter admin.LogExporter) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.logExporter = exporter
}

func (g *Gateway) Run(ctx context.Context) error {
	return g.RunVersion(ctx, "dev")
}

func (g *Gateway) RunVersion(ctx context.Context, version string) error {
	g.mu.RLock()

	cfg := g.active

	adminAddr := g.adminAddr

	logExporter := g.logExporter

	initErr := g.initErr

	g.mu.RUnlock()

	if initErr != nil {
		return fmt.Errorf("initialize Shelly client: %w", initErr)
	}

	if err := config.ValidateEnabledTools(cfg); err != nil {
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	restartRequested := make(chan struct{}, 1)

	// Reserve every socket before serving traffic. Never terminate another
	// process to make a conflicting bind succeed.
	var listeners []*httpserver.Bound
	fbsServer := fbs.NewServer(cfg.Bind, g.SafeOutput(), g.shelly, g.statusStore)
	for _, tool := range cfg.Tools {
		if !tool.Enabled {
			continue
		}
		l, err := fbsServer.BindTool(runCtx, tool)
		if err != nil {
			return abortStartup(listeners, err)
		}
		listeners = append(listeners, l)
	}
	enabledCount := len(listeners)
	if adminAddr != "" {
		adminServer := admin.New(adminAddr, g, g.shelly, g.statusStore, restartRequested)
		adminServer.SetLogExporter(logExporter)
		l, err := adminServer.Bind(runCtx, version)
		if err != nil {
			return abortStartup(listeners, err)
		}
		listeners = append(listeners, l)
	}
	if runCtx.Err() != nil {
		return abortStartup(listeners, nil)
	}

	return serveListeners(runCtx, cancel, listeners, restartRequested, enabledCount, adminAddr)
}

func abortStartup(listeners []*httpserver.Bound, err error) error {
	if errors.Is(err, context.Canceled) {
		err = nil
	}
	for _, l := range listeners {
		err = errors.Join(err, l.Close())
	}
	return err
}

// serveListeners owns the bound sockets until every server has stopped.
func serveListeners(runCtx context.Context, cancel context.CancelFunc, listeners []*httpserver.Bound, restartRequested <-chan struct{}, enabledCount int, adminAddr string) error {
	errCh := make(chan error, len(listeners))
	var wg sync.WaitGroup
	for _, l := range listeners {
		wg.Go(func() {
			if err := l.Serve(runCtx); err != nil {
				errCh <- err
			}
		})
	}
	log.Printf("fbs-interlock-gateway started with %d enabled tool(s) admin=%q", enabledCount, adminAddr)

	var runErr error
	select {
	case <-runCtx.Done():
		log.Println("shutdown requested")
	case <-restartRequested:
		log.Println("restart requested from admin UI")
	case runErr = <-errCh:
	}

	cancel()
	wg.Wait()
	close(errCh)
	// A stop or restart may win the select before a shutdown error arrives.
	for err := range errCh {
		runErr = errors.Join(runErr, err)
	}
	if runErr == nil {
		log.Println("shutdown complete")
	}
	return runErr
}

// ActiveConfigSnapshot isolates refresh workers from subsequent editor saves.
func (g *Gateway) ActiveConfigSnapshot() config.Config {
	return config.Clone(g.active)
}

// ConfigSnapshot returns the latest persisted configuration for the editor.
func (g *Gateway) ConfigSnapshot() config.Config {
	cfg, _ := g.EditorSnapshot()
	return cfg
}

// EditorSnapshot reads the saved values and their opaque revision together.
func (g *Gateway) EditorSnapshot() (config.Config, string) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	if g.saved != nil {
		return config.Clone(*g.saved), g.revision
	}
	return g.ActiveConfigSnapshot(), g.revision
}

func (g *Gateway) RestartRequired() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()

	return g.saved != nil
}

func (g *Gateway) SafeOutput() bool {
	return config.SafeOutput(g.active)
}

func (g *Gateway) UpdateConfig(newCfg config.Config) error {
	g.saveMu.Lock()
	defer g.saveMu.Unlock()
	_, err := g.replaceConfigLocked(newCfg)
	return err
}

// EditConfig serializes the entire read/merge/write operation with direct
// replacements. Never hold mu over disk I/O. Readers see the previous snapshot
// until Replace has committed SQLite and attempted the compatibility mirror.
func (g *Gateway) EditConfig(ctx context.Context, expected string, edit func(config.Config) config.Config) (string, error) {
	g.saveMu.Lock()
	defer g.saveMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	current, revision := g.EditorSnapshot()
	if expected != "" && expected != revision {
		return "", admin.ErrConfigConflict
	}
	updated := edit(current)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return g.replaceConfigLocked(updated)
}

// ValidateForSave checks the same local TLS material that startup will load.
// Run before opening a write transaction, including for HTTP-only fleets.
func ValidateForSave(cfg config.Config) error {
	if err := config.Validate(cfg); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}
	if err := shelly.ValidateTLSConfig(cfg.Defaults.ShellyTLS); err != nil {
		return fmt.Errorf("invalid Shelly TLS configuration: %w", err)
	}
	return nil
}

// Caller holds saveMu. A failed write leaves both values and revision intact.
func (g *Gateway) replaceConfigLocked(newCfg config.Config) (string, error) {
	config.ApplyDefaults(&newCfg)
	newCfg = config.Clone(newCfg)

	if err := ValidateForSave(newCfg); err != nil {
		return "", err
	}
	if g.persistence == nil {
		return "", fmt.Errorf("failed to write config: no configuration persistence store configured")
	}
	if err := g.persistence.Replace(newCfg); err != nil {
		return "", fmt.Errorf("failed to write config: %w", err)
	}

	revision := rand.Text()
	g.mu.Lock()
	g.revision = revision
	g.saved = &newCfg
	g.mu.Unlock()

	return revision, nil
}
