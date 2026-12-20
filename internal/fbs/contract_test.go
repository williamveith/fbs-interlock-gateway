package fbs

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/shelly"
)

func TestToolServerDeadlines(t *testing.T) {
	s, _ := newTestServer(false, &fakeShellyClient{})
	server := s.toolServer(testTool())
	if server.ReadHeaderTimeout != 2*time.Second || server.ReadTimeout != 3*time.Second || server.IdleTimeout != 30*time.Second || server.WriteTimeout != 0 {
		t.Fatalf("unexpected header/read/idle/write deadlines: %v/%v/%v/%v", server.ReadHeaderTimeout, server.ReadTimeout, server.IdleTimeout, server.WriteTimeout)
	}
}

func TestLogFieldBoundaries(t *testing.T) {
	tool := testTool()
	for _, n := range []int{79, 80, 81} {
		tool.InterlockName = strings.Repeat("x", n)
		if got := logTool(tool); got != strings.Repeat("x", min(n, 80)) {
			t.Errorf("tool length %d logged as %d bytes", n, len(got))
		}
	}
	// Leading zeros keep the port valid while exercising the exact byte limit.
	const prefix = "127.0.0.1:"
	peer := prefix + strings.Repeat("0", 64-len(prefix)-1) + "1"
	if got := logRemote(peer); got != peer {
		t.Errorf("64-byte peer: %q", got)
	}
	for _, remote := range []string{peer + "0", "invalid", "[fe80::1%en0]:80"} {
		if got := logRemote(remote); got != "unknown" {
			t.Errorf("unexpected peer %q", got)
		}
	}
}

type unscheduledStatusClient struct{ fakeShellyClient }

func (*unscheduledStatusClient) GetStatusOrdered(context.Context, config.Tool, shelly.RevisionSource) (shelly.SwitchStatus, uint64, error) {
	return shelly.SwitchStatus{}, 0, context.Canceled
}

type failureCounter struct {
	StatusRecorder
	calls int
}

func (r *failureCounter) RecordFailure(config.Tool, bool, error, uint64) { r.calls++ }

func TestUnscheduledRequestPublishesNoEvidence(t *testing.T) {
	recorder := &failureCounter{}
	s := NewServer("127.0.0.1", true, &unscheduledStatusClient{}, recorder)
	w := httptest.NewRecorder()
	s.toolHandler(testTool()).ServeHTTP(w, httptest.NewRequest("GET", "/status", nil))
	if recorder.calls != 0 || w.Body.String() != string(fbsOn) {
		t.Fatalf("published %d times, fallback %q", recorder.calls, w.Body.String())
	}
}
