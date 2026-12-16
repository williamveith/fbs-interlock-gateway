package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/shelly"
	"github.com/williamveith/fbs-interlock-gateway/internal/status"
)

type pausedProbe struct {
	*shelly.Client
	before bool
	pause  func()
}

func (p pausedProbe) GetStatusAdminOrdered(ctx context.Context, tool config.Tool, source shelly.RevisionSource) (shelly.SwitchStatus, uint64, error) {
	if p.before {
		p.pause()
	}
	result, revision, err := p.Client.GetStatusAdminOrdered(ctx, tool, source)
	if !p.before {
		p.pause()
	}
	return result, revision, err
}

func TestRefreshOrdersEachProbeAgainstCommands(t *testing.T) {
	for _, tt := range []struct {
		name         string
		before, fail bool
		want         status.OutputSource
	}{
		{"probe scheduled after command", true, false, status.Observed},
		{"probe failed after command", true, true, status.Fallback},
		{"observation published late", false, false, status.Acknowledged},
		{"failure published late", false, true, status.Acknowledged},
	} {
		t.Run(tt.name, func(t *testing.T) {
			device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/rpc/Switch.Set":
					w.Write([]byte(`{"was_on":false}`))
				case "/rpc/Switch.GetStatus":
					if tt.fail {
						http.Error(w, "offline", http.StatusServiceUnavailable)
						return
					}
					w.Write([]byte(`{"id":0,"output":false}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer device.Close()
			tool := config.Tool{InterlockName: "test", IP: device.Listener.Addr().String(), Port: 8081, Enabled: true}
			store := &fakeConfigStore{cfg: config.Config{Tools: []config.Tool{tool}}}
			paused, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			client := shelly.NewClient(time.Second)
			probe := pausedProbe{client, tt.before, func() { close(paused); <-resume }}
			server := newTestAdminServer("127.0.0.1:0", store, probe, nil)
			server.statusSnapshot(true)
			select {
			case <-paused:
			case <-time.After(3 * time.Second):
				t.Fatal("fleet refresh did not reach the pause")
			}
			cache := server.statusStore
			revision, err := client.SetOrdered(t.Context(), tool, true, cache)
			if err != nil {
				t.Fatal(err)
			}
			cache.RecordAcknowledgment(tool, true, revision)
			command := cache.Snapshot()[0]
			release()
			waitForStatusRefresh(t, server)
			got := cache.Snapshot()[0]
			if got.OutputSource != tt.want || got.Output != (!tt.before) || got.Connected != (tt.want != status.Fallback) ||
				(!tt.before && got != command) {
				t.Fatalf("unexpected status after overlapping refresh and command: %+v", got)
			}
		})
	}
}
