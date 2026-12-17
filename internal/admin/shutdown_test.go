package admin

import (
	"context"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/shelly"
)

func TestShutdownCancelsAndJoinsActiveRefresh(t *testing.T) {
	started := make(chan struct{})
	finished := make(chan struct{})
	store := &fakeConfigStore{cfg: config.Config{Tools: []config.Tool{{Enabled: true, Port: 8081}}}}
	server := newTestAdminServer("127.0.0.1:0", store, fakeStatusClient{
		getStatusAdmin: func(ctx context.Context, _ config.Tool) (shelly.SwitchStatus, error) {
			close(started)
			<-ctx.Done()
			close(finished)
			return shelly.SwitchStatus{}, ctx.Err()
		},
	}, nil)
	before := server.statusStore.Snapshot()[0]
	server.statusSnapshot(true)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("refresh never started")
	}
	ctx, cancel := context.WithCancel(t.Context())
	bound, err := server.Bind(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := bound.Serve(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	default:
		t.Fatal("server returned before the refresh exited")
	}
	if got := server.statusStore.Snapshot()[0]; got != before {
		t.Fatalf("shutdown recorded a false device failure: %+v", got)
	}
	if _, running := server.statusSnapshot(true); running {
		t.Fatal("refresh started during shutdown")
	}
}
