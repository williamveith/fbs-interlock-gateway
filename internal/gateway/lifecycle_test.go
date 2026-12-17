package gateway

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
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

// An intentionally empty fleet must remain manageable. Use a test-only
// loopback port and the normal allowed Host header for the Admin middleware.
func TestReadinessForEmptyFleet(t *testing.T) {
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := reservation.Addr().String()
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	g := NewWithStore(config.Config{}, nil, addr)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	done := make(chan error, 1)
	go func() { done <- g.RunVersion(ctx, "v1.2.3") }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/ready", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "127.0.0.1:18090"
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			defer res.Body.Close()
			// Both Unix and Windows maintenance scripts verify this compact response.
			body, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != http.StatusOK || string(body) != "{\"ready\":true,\"version\":\"v1.2.3\"}\n" ||
				!strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
				t.Fatalf("readiness %d %q: %v", res.StatusCode, body, err)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("no readiness: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
}
