package admin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/shelly"
)

func TestAdminTimeoutPolicy(t *testing.T) {
	if readHeaderTimeout != 2*time.Second || readTimeout != 10*time.Second || writeTimeout != 10*time.Second || idleTimeout != 30*time.Second || restartDelay != 500*time.Millisecond || logExportTimeout != 5*time.Minute {
		t.Fatal("unexpected admin server timeouts or restart delay")
	}
}

func TestReadinessDuringDrain(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	handler := readinessHandler(ctx, "v1")
	check := func(method string, status int, body, allow string) {
		t.Helper()
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest(method, "/api/ready", nil))
		if w.Code != status || strings.TrimSpace(w.Body.String()) != body || w.Header().Get("Allow") != allow {
			t.Fatalf("%s: %d %q, Allow %q", method, w.Code, w.Body.String(), w.Header().Get("Allow"))
		}
	}
	check("GET", 200, `{"ready":true,"version":"v1"}`, "")
	check("POST", 405, "method not allowed", "GET")
	cancel()
	check("GET", 503, "gateway stopping", "")
}

func TestEditorBoundaries(t *testing.T) {
	var id switchIDInput
	if err := id.UnmarshalJSON([]byte("9007199254740991")); err != nil || !id.set || id.value != config.MaxSwitchID {
		t.Fatalf("maximum ID: %+v %v", id, err)
	}
	current := []config.Tool{{InterlockName: "First", Port: 8081}}
	got := matchExistingTools(current, []adminToolRequest{{InterlockName: "first", Port: 8082}, {InterlockName: " FIRST ", Port: 8083}})
	if got[0] != &current[0] || got[1] != nil {
		t.Fatal("one stored tool must match at most once")
	}
	blank, name := "  ", " user "
	if normalizeOptionalString(&blank) != nil {
		t.Fatal("blank value was retained")
	}
	if p := normalizeOptionalString(&name); p == nil || *p != "user" {
		t.Fatal("nonempty value was lost")
	}
}

func TestAdminOriginAndLoopback(t *testing.T) {
	req := httptest.NewRequest("GET", "http://localhost:18090/", nil)
	if !originMatchesRequest("https://localhost:18090", req) || originMatchesRequest("ftp://localhost:18090", req) {
		t.Fatal("unexpected origin scheme decision")
	}
	if isLoopbackAdminAddress("192.0.2.5:18090") || !isLoopbackAdminAddress("[::1]:18090") {
		t.Fatal("unexpected listener address decision")
	}
}

func TestRefreshDiagnostics(t *testing.T) {
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	for _, mode := range []string{"empty", "canceled", "deadline"} {
		logs.Reset()
		cfg := config.Config{}
		if mode != "empty" {
			cfg.Tools = []config.Tool{{Enabled: true, Port: 8081}}
		}
		srv := newTestAdminServer("127.0.0.1:0", &fakeConfigStore{cfg: cfg}, nil, nil)
		ctx, cancel := context.WithCancel(t.Context())
		if mode == "canceled" {
			cancel()
		}
		if mode == "deadline" {
			cancel()
			ctx, cancel = context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		}
		srv.cancelRefresh = cancel
		srv.refreshDone = make(chan struct{})
		srv.refreshStatuses(ctx)
		cancel()
		if strings.Contains(logs.String(), "admin status refresh failed:") != (mode == "deadline") {
			t.Fatalf("%s: %q", mode, logs.String())
		}
	}
}

type exportResponse struct {
	*httptest.ResponseRecorder
	deadlineErr error
	deadline    time.Time
}

func (w *exportResponse) SetWriteDeadline(d time.Time) error { w.deadline = d; return w.deadlineErr }

type brokenJSONWriter struct{ *httptest.ResponseRecorder }

func (brokenJSONWriter) Write([]byte) (int, error) { return 0, errors.New("sink failure") }

func TestExportDiagnostics(t *testing.T) {
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	for _, tc := range []struct {
		deadline, export error
		warn             bool
	}{
		{nil, nil, false}, {http.ErrNotSupported, nil, false}, {errors.New("deadline unavailable"), errors.New("export error"), true},
	} {
		logs.Reset()
		srv := &Server{logExporter: &testLogExporter{err: tc.export}}
		w := &exportResponse{ResponseRecorder: httptest.NewRecorder(), deadlineErr: tc.deadline}
		before := time.Now()
		srv.handleLogExport(w, httptest.NewRequest("POST", "/api/logs/export", nil))
		if w.deadline.Before(before.Add(5*time.Minute)) || w.deadline.After(time.Now().Add(5*time.Minute)) {
			t.Fatal("unexpected deadline")
		}
		got := logs.String()
		if strings.Contains(got, "could not extend write deadline") != tc.warn || strings.Contains(got, "admin log export failed:") != (tc.export != nil) || strings.Contains(got, "admin log export completed") != (tc.export == nil) {
			t.Fatalf("unexpected export diagnostics: %s", got)
		}
	}
}
func TestJSONDiagnostics(t *testing.T) {
	for _, tc := range []struct{ body, want string }{{"{} {}", "request body must contain exactly one JSON value"}, {"{} !", "invalid trailing data:"}} {
		var dst struct{}
		err := decodeSingleJSON(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(tc.body)), 128, &dst)
		if err == nil || !strings.HasPrefix(err.Error(), tc.want) {
			t.Fatalf("%q: %v", tc.body, err)
		}
	}
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	writeJSON(brokenJSONWriter{httptest.NewRecorder()}, 200, true)
	if !strings.Contains(logs.String(), "failed to write JSON response: sink failure") {
		t.Fatal("missing write failure diagnostic")
	}
}

func TestRefreshWorkerLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Hold all admitted probes until the scheduler has no runnable work.
		const limit = 32
		cfg := config.Config{}
		for i := range limit + 3 {
			cfg.Tools = append(cfg.Tools, config.Tool{InterlockName: fmt.Sprintf("unit-%d", i), IP: fmt.Sprintf("192.0.2.%d", i+1), Port: 8081 + i, Enabled: true})
		}
		started := make(chan int, len(cfg.Tools))
		release := make(chan struct{})
		client := fakeStatusClient{getStatusAdmin: func(ctx context.Context, tool config.Tool) (shelly.SwitchStatus, error) {
			started <- tool.Port
			<-release
			return shelly.SwitchStatus{}, nil
		}}
		srv := newTestAdminServer("127.0.0.1:0", &fakeConfigStore{cfg: cfg}, client, nil)
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- srv.collectStatuses(ctx) }()
		synctest.Wait()
		admitted := len(started)
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if admitted != limit {
			t.Fatalf("concurrent probes = %d, want %d", admitted, limit)
		}
		close(started)
		seen := map[int]bool{}
		for port := range started {
			seen[port] = true
		}
		for _, tool := range cfg.Tools {
			if !seen[tool.Port] {
				t.Errorf("missed port %d", tool.Port)
			}
		}
	})
}
