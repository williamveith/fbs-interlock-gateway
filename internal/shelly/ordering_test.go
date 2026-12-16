package shelly

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/status"
)

func TestOrderedRetryAfterInterveningCommand(t *testing.T) {
	// Virtual time keeps the retry in backoff until the command has run.
	synctest.Test(t, func(t *testing.T) {
		client := NewClient(time.Second)
		tool := config.Tool{IP: "device.test", Port: 8081, Enabled: true}
		cache := status.New(config.Config{Tools: []config.Tool{tool}}, false)
		reads := 0
		client.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			body := `{"was_on":false}`
			if req.URL.Path == "/rpc/Switch.GetStatus" {
				reads++
				if reads == 1 {
					return nil, timeoutTestError{}
				}
				body = `{"id":0,"output":false}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		})
		done := make(chan struct{})
		go func() {
			defer close(done)
			result, revision, err := client.GetStatusAdminOrdered(t.Context(), tool, cache)
			if err != nil || revision != 3 {
				t.Errorf("retry revision = %d, error = %v", revision, err)
				return
			}
			cache.RecordSuccess(tool, result.Output, revision)
		}()
		synctest.Wait()
		revision, err := client.SetOrdered(t.Context(), tool, true, cache)
		if err != nil || revision != 2 {
			t.Fatalf("command revision = %d, error = %v", revision, err)
		}
		cache.RecordAcknowledgment(tool, true, revision)
		<-done
		if got := cache.Snapshot()[0]; reads != 2 || got.Output || got.OutputSource != status.Observed {
			t.Fatalf("retry must supersede intervening command, reads=%d row=%+v", reads, got)
		}
	})
}

func TestUnscheduledOperationsHaveNoRevision(t *testing.T) {
	client := NewClient(time.Second)
	tool := config.Tool{IP: "device.test", Port: 8081, Enabled: true}
	cache := status.New(config.Config{Tools: []config.Tool{tool}}, false)
	state := client.authState(deviceKey(tool))
	_, release, err := state.acquireRequest(t.Context(), requestPriorityFBS)
	if err != nil {
		t.Fatal(err)
	}
	if _, rev, err := client.GetStatusAdminOrdered(t.Context(), tool, cache); rev != 0 || !errors.Is(err, ErrAdminStatusDeferred) {
		t.Fatalf("busy Admin probe revision = %d, error = %v", rev, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	release()
	if rev, err := client.SetOrdered(ctx, tool, true, cache); rev != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled command revision = %d, error = %v", rev, err)
	}
	if next := cache.NextRevision(); next != 1 {
		t.Fatal("unscheduled operation consumed a revision")
	}
}
