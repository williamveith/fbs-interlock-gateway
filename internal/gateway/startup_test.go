package gateway

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/applog"
	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/httpserver"
)

func TestStartupRollsBackToolOnAdminBindFailure(t *testing.T) {
	cfg := testConfig("off")
	var addr string
	for port := config.MinToolPort; port <= config.MaxToolPort; port++ {
		candidate := net.JoinHostPort(cfg.Bind, strconv.Itoa(port))
		l, err := net.Listen("tcp", candidate)
		if err != nil {
			continue
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		addr = candidate
		cfg.Tools[0].Port = port
		break
	}
	if addr == "" {
		t.Fatal("no available loopback tool port")
	}
	g := NewWithStore(cfg, nil, "192.0.2.1:8080")
	archive := new(applog.AsyncStore)
	g.SetLogExporter(archive)
	if g.logExporter != archive {
		t.Fatal("log exporter not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := g.Run(ctx); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("admin bind = %v", err)
	}
	rebound, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("tool listener leaked: %v", err)
	}
	rebound.Close()
}

func TestServeListenerFailureCancelsRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	b, err := httpserver.Bind(ctx, &http.Server{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	err = serveListeners(ctx, cancel, []*httpserver.Bound{b}, nil, 1, "")
	if !errors.Is(err, net.ErrClosed) || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("serve = %v, context = %v", err, ctx.Err())
	}
}

func TestNoStorePreservesConfig(t *testing.T) {
	g := NewWithStore(testConfig("off"), nil, "")
	if err := g.UpdateConfig(testConfig("on")); err == nil || !strings.Contains(err.Error(), "no configuration persistence") {
		t.Fatalf("save = %v", err)
	}
	if g.ConfigSnapshot().Defaults.SafeStateOnError != "off" {
		t.Fatal("published unsaved state")
	}
}

func TestCanceledStartupStillReportsCleanupErrors(t *testing.T) {
	if err := abortStartup(nil, context.Canceled); err != nil {
		t.Fatalf("clean cancellation: %v", err)
	}
	b, err := httpserver.Bind(t.Context(), &http.Server{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	err = abortStartup([]*httpserver.Bound{b}, context.Canceled)
	if !errors.Is(err, net.ErrClosed) || errors.Is(err, context.Canceled) {
		t.Fatalf("cleanup result: %v", err)
	}
}
