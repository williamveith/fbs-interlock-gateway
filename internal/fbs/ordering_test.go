package fbs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/shelly"
	"github.com/williamveith/fbs-interlock-gateway/internal/status"
)

// Pause after the real scheduler releases the device but before the FBS
// handler sees the result. The next handler is free to publish first.
type delayedClient struct {
	*shelly.Client
	pause func()
}

func (c delayedClient) GetStatusOrdered(ctx context.Context, tool config.Tool, source shelly.RevisionSource) (shelly.SwitchStatus, uint64, error) {
	result, revision, err := c.Client.GetStatusOrdered(ctx, tool, source)
	c.pause()
	return result, revision, err
}

func (c delayedClient) SetOrdered(ctx context.Context, tool config.Tool, on bool, source shelly.RevisionSource) (uint64, error) {
	revision, err := c.Client.SetOrdered(ctx, tool, on, source)
	c.pause()
	return revision, err
}

func TestDelayedFBSResultCannotReplaceNewerEvidence(t *testing.T) {
	const observedOff = `{"id":0,"output":false}`
	const observedOn = `{"id":0,"output":true}`
	const accepted = `{"was_on":false}`
	for _, tt := range []struct {
		name, first, second     string
		firstRPC, secondRPC     string
		firstReply, secondReply []byte
		source                  status.OutputSource
	}{
		{"read then command", "/status", "/on", observedOff, accepted, fbsOff, fbsOn, status.Acknowledged},
		{"command then read", "/on", "/status", accepted, observedOff, fbsOn, fbsOff, status.Observed},
		{"two commands", "/on", "/off", accepted, accepted, fbsOn, fbsOff, status.Acknowledged},
		{"two reads", "/status", "/status", observedOn, observedOff, fbsOn, fbsOff, status.Observed},
		{"failed command then read", "/on", "/status", "", observedOn, fbsOff, fbsOn, status.Observed},
		{"read then failed command", "/status", "/on", observedOn, "", fbsOn, fbsOff, status.Fallback},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := tt.firstRPC
				if calls.Add(1) > 1 {
					body = tt.secondRPC
				}
				if body == "" {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				w.Write([]byte(body))
			}))
			defer device.Close()
			tool := testTool()
			tool.IP = device.Listener.Addr().String()
			store := status.New(config.Config{Tools: []config.Tool{tool}}, false)
			client := shelly.NewClient(time.Second)
			paused, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			delayed := delayedClient{client, func() { close(paused); <-resume }}
			run := func(c ShellyClient, path string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				NewServer("", false, c, store).handleFBSRequest(w, httptest.NewRequest(http.MethodGet, path, nil), tool)
				return w
			}
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- run(delayed, tt.first) }()
			select {
			case <-paused:
			case <-time.After(3 * time.Second):
				t.Fatal("first operation did not finish")
			}
			second := run(client, tt.second)
			latest := store.Snapshot()[0]
			if second.Code != http.StatusOK || second.Body.String() != string(tt.secondReply) ||
				latest.OutputSource != tt.source || latest.Output != (string(tt.secondReply) == string(fbsOn)) ||
				latest.Connected != (tt.source != status.Fallback) {
				t.Fatalf("second response %s, unexpected row %+v", second.Body.String(), latest)
			}
			release()
			first := <-done
			if first.Code != http.StatusOK || first.Body.String() != string(tt.firstReply) || calls.Load() != 2 {
				t.Fatalf("first response %s, RPC count %d", first.Body.String(), calls.Load())
			}
			if got := store.Snapshot()[0]; got != latest {
				t.Fatalf("delayed result changed newer row from %+v to %+v", latest, got)
			}
		})
	}
}

func TestCanceledFBSRequestPreservesLastDeviceResult(t *testing.T) {
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("canceled request reached device")
	}))
	defer device.Close()
	tool := testTool()
	tool.IP = device.Listener.Addr().String()
	server, store := newTestServer(false, shelly.NewClient(time.Second))
	store.RecordSuccess(tool, true, store.NextRevision())
	before := store.Snapshot()[0]
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, path := range []string{"/status", "/off"} {
		w := httptest.NewRecorder()
		server.handleFBSRequest(w, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil), tool)
		if w.Code != http.StatusOK || w.Body.String() != string(fbsOff) || store.Snapshot()[0] != before {
			t.Fatalf("%s must return the fallback without replacing the last observation", path)
		}
	}
}
