package gateway

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/httpserver"
)

func TestRunBindsEnabledTool(t *testing.T) {
	cfg := testConfig("off")
	// A malformed numeric address fails locally without reserving a fixed tool port.
	cfg.Bind = "127.0.0.1:invalid"
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := NewWithStore(cfg, nil, "").Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "bind tool=") {
		t.Fatalf("expected tool bind error, got %v", err)
	}
}

func TestServeListenersShutdownResult(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
	}{
		{"clean", nil}, {"cleanup failure", errors.New("cleanup failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			l, err := httpserver.Bind(ctx, &http.Server{Addr: "127.0.0.1:0"})
			if err != nil {
				t.Fatal(err)
			}
			l.AfterServe = func() error { return tc.failure }
			restart := make(chan struct{}, 1)
			restart <- struct{}{}
			var buf bytes.Buffer
			defer log.SetOutput(log.Writer())
			log.SetOutput(&buf)
			err = serveListeners(ctx, cancel, []*httpserver.Bound{l}, restart, 1, "")
			if !errors.Is(err, tc.failure) {
				t.Fatalf("shutdown error = %v, want %v", err, tc.failure)
			}
			if strings.Contains(buf.String(), "shutdown complete") != (tc.failure == nil) {
				t.Fatalf("incorrect shutdown log: %s", buf.String())
			}
		})
	}
}
