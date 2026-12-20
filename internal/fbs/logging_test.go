package fbs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/williamveith/fbs-interlock-gateway/internal/applog"
	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/shelly"
)

type unreadBody struct{ reads int }

func (b *unreadBody) Read([]byte) (int, error) { b.reads++; return 0, io.EOF }
func (*unreadBody) Close() error               { return nil }

func TestRequestLogsAreBoundedAndRedacted(t *testing.T) {
	archive, err := applog.Open(t.TempDir(), applog.DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	async := applog.NewAsyncStore(archive)
	defer func() {
		if err := async.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	var primary, export bytes.Buffer
	previous := log.Writer()
	log.SetOutput(io.MultiWriter(&primary, async))
	defer log.SetOutput(previous)

	const secret = "DO_NOT_LOG"
	client := &fakeShellyClient{status: shelly.SwitchStatus{Output: true}, setErr: &shelly.HTTPError{StatusCode: 503, Status: secret, Body: secret}}
	server, _ := newTestServer(false, client)
	tool := testTool()
	tool.InterlockName = "tool\n" + strings.Repeat("x", 1000) + secret
	handler := server.toolHandler(tool)
	for _, tc := range []struct {
		method, target string
		code           int
	}{
		{"GET", "/status", 200}, {"GET", "/on", 200}, {"GET", "/off?password=" + secret, 400},
		{"POST", "/" + secret, 405}, {secret, "/status", 405}, {"GET", "/" + secret, 404},
	} {
		req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(secret))
		req.Host = secret
		for _, key := range []string{"User-Agent", "Authorization", "Accept", "Content-Type", "Cookie", "X-Forwarded-For"} {
			req.Header.Set(key, secret)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != tc.code {
			t.Fatalf("unexpected status %d", res.Code)
		}
	}
	if err := async.Export(t.Context(), &export); err != nil {
		t.Fatal(err)
	}
	for _, logs := range []string{primary.String(), export.String()} {
		if strings.Contains(logs, secret) || strings.Contains(logs, "body=") || strings.Contains(logs, "url=") || strings.Contains(logs, "auth_present") {
			t.Fatal("request content reached log output")
		}
		if strings.Count(logs, "FBS_IN ") != 6 || strings.Count(logs, "FBS_OUT ") != 6 {
			t.Fatal("missing request pair")
		}
		for _, field := range []string{`tool="tool\n`, "port=8081", "op=status", "remote=192.0.2.1:1234", "method=OTHER", "op=unknown", "duration=",
			"status=404", "failure=rejected_path", "failure=rejected_query", "failure=rejected_method",
			"outcome=observed reported=on failure=none", "outcome=fallback reported=off failure=device_http device_status=503"} {
			if !strings.Contains(logs, field) {
				t.Errorf("missing %q", field)
			}
		}
		for _, line := range strings.Split(logs, "\n") {
			if len(line) > 512 {
				t.Fatal("oversized log entry")
			}
		}
	}
}

func TestLoggingNeverReadsOrReplacesBody(t *testing.T) {
	server, _ := newTestServer(false, &fakeShellyClient{})
	for _, path := range []string{"/status", "/on", "/off", "/status?bad", "/unknown"} {
		req := httptest.NewRequest("GET", path, nil)
		body := new(unreadBody)
		req.Body, req.ContentLength = body, 1<<20
		server.toolHandler(testTool()).ServeHTTP(httptest.NewRecorder(), req)
		if body.reads != 0 || req.Body != body {
			t.Fatalf("handler accessed body for %q", path)
		}
	}
}

type panicClient struct{ fakeShellyClient }

func (*panicClient) SetOrdered(context.Context, config.Tool, bool, shelly.RevisionSource) (uint64, error) {
	panic("sensitive panic")
}

type failedWriter struct{ *httptest.ResponseRecorder }

func (failedWriter) Write([]byte) (int, error) { return 0, errors.New("sensitive writer error") }

func TestPanicAndWriteErrorsDoNotLogDetails(t *testing.T) {
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	server, _ := newTestServer(false, &panicClient{})
	w := httptest.NewRecorder()
	handler := server.toolHandler(testTool())
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/on", nil))
	if w.Body.String() != string(fbsOff) {
		t.Fatal("missing panic fallback")
	}
	if strings.Contains(logs.String(), "sensitive") || !strings.Contains(logs.String(), "failure=panic write_failed=false") {
		t.Fatalf("unexpected panic fallback log: %s", logs.String())
	}
	logs.Reset()
	handler.ServeHTTP(failedWriter{httptest.NewRecorder()}, httptest.NewRequest("GET", "/status", nil))
	if strings.Contains(logs.String(), "sensitive") || !strings.Contains(logs.String(), "write_failed=true") {
		t.Fatal("unsafe or incomplete failure log")
	}
}
