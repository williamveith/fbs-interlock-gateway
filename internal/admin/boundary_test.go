package admin

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/status"
)

func TestStatusCertificateUnavailableOrFuture(t *testing.T) {
	now := time.Now()
	row := status.ToolStatus{Protocol: "https", IP: "device.test"}
	if got := certificateState(row, nil, now); got.State != "unknown" {
		t.Fatal(got)
	}
	client := fakeCertificateClient{row.IP: {NotBefore: now.Add(time.Hour), NotAfter: now.Add(48 * time.Hour)}}
	if got := certificateState(row, client, now); got.State != "not_yet_valid" {
		t.Fatal(got)
	}
}

func TestAdminBoundaryFailures(t *testing.T) {
	if isLoopbackAdminAddress("localhost") || !isLoopbackAdminAddress("LOCALHOST:0") {
		t.Fatal("invalid loopback classification")
	}
	for _, addr := range []string{"0.0.0.0:0", "127.0.0.1:99999"} {
		s := &Server{addr: addr}
		if b, err := s.Bind(t.Context(), "test"); err == nil {
			b.Close()
			t.Fatalf("bound %s", addr)
		}
	}
	s := new(Server)
	w := httptest.NewRecorder()
	s.handleStatus(w, httptest.NewRequest("POST", "/status", nil))
	if w.Code != 405 || w.Header().Get("Allow") != "GET" {
		t.Fatalf("status = %d, headers = %v", w.Code, w.Header())
	}
	if err := s.stopRefresh(); err != nil || !s.stopping {
		t.Fatalf("stop idle refresh: %v", err)
	}
	w = httptest.NewRecorder()
	writeJSON(w, 200, map[string]any{"invalid": make(chan int)})
	if w.Code != 500 || !strings.Contains(w.Body.String(), "failed to encode response") {
		t.Fatalf("response = %d %q", w.Code, w.Body)
	}
}

func TestEmptyEditorValuesRemainAbsent(t *testing.T) {
	blank := " \t"
	if cloneTrimmedStringPointer(nil) != nil || cloneTrimmedStringPointer(&blank) != nil {
		t.Fatal("empty value became present")
	}
}

type statusWithCertificate struct {
	fakeStatusClient
	fakeCertificateClient
}

func TestStatusWithProvider(t *testing.T) {
	s := newTestAdminServer("127.0.0.1:0", &fakeConfigStore{}, statusWithCertificate{}, nil)
	exporter := new(testLogExporter)
	s.SetLogExporter(exporter)
	if s.logExporter != exporter {
		t.Fatal("exporter not registered")
	}
	r := httptest.NewRequest("GET", "/status", nil)
	if originMatchesRequest("http://%", r) {
		t.Fatal("malformed origin matched")
	}
	w := httptest.NewRecorder()
	s.handleStatus(w, r)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("response %d %s", w.Code, w.Body)
	}
}

func TestAdminShutdownDeadlineAndQueuedRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		pending := make(chan struct{}, 1)
		pending <- struct{}{}
		s := &Server{cancelRefresh: cancel, refreshDone: make(chan struct{}), restartRequested: pending}
		w := httptest.NewRecorder()
		s.handleRestart(w, httptest.NewRequest("POST", "/restart", nil))
		if err := s.stopRefresh(); err == nil || ctx.Err() != context.Canceled {
			t.Fatalf("stop: %v, context: %v", err, ctx.Err())
		}
		if w.Code != 200 || len(pending) != 1 {
			t.Fatalf("restart: %d, pending: %d", w.Code, len(pending))
		}
	})
}
