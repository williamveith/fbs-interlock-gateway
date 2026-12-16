package gateway

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func TestRunPropagatesAdminBindFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	// No tools are enabled. Only the test-owned Admin address is involved.
	g := NewWithStore(config.Config{}, nil, listener.Addr().String())
	err = g.Run(ctx)
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "listen" || ctx.Err() != nil {
		t.Fatalf("lost Admin bind failure: %v", err)
	}
}

func TestShutdownRetainsAdminStartupError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	g := NewWithStore(config.Config{}, nil, "0.0.0.0:0")
	if err := g.Run(ctx); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("cancellation masked unsafe Admin address: %v", err)
	}
}

func TestCanceledMergeDoesNotPersist(t *testing.T) {
	g := NewWithStore(testConfig("off"), saveFunc(func(config.Config) error {
		t.Fatal("persisted changes after cancellation")
		return nil
	}), "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, before := g.EditorSnapshot()
	_, err := g.EditConfig(ctx, before, func(cfg config.Config) config.Config {
		cfg.Tools[0].Port = 8082
		cancel()
		return cfg
	})
	saved, after := g.EditorSnapshot()
	if !errors.Is(err, context.Canceled) || after != before || saved.Tools[0].Port != 8081 || g.RestartRequired() {
		t.Fatalf("canceled edit changed saved state: %v", err)
	}
}
