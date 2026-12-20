package httpserver

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// Use a real TCP connection. Serve returns on listener close even when the
// request is still blocked inside the simulated device operation.
func TestShutdownWithActiveRequest(t *testing.T) {
	for _, mode := range []string{"graceful", "forced", "unresponsive"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			started := make(chan context.Context, 1)
			stopping := make(chan struct{})
			release := make(chan struct{})
			finished := make(chan struct{})
			server := &http.Server{
				Addr: listener.Addr().String(),
				Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					defer close(finished)
					started <- r.Context()
					<-release
					if mode == "graceful" {
						_, _ = io.WriteString(w, "complete")
					}
				}),
			}
			server.RegisterOnShutdown(func() { close(stopping) })
			grace, drain := time.Second, time.Second
			if mode != "graceful" {
				grace = 40 * time.Millisecond
			}
			if mode == "unresponsive" {
				drain = 40 * time.Millisecond
			}
			result := make(chan error, 1)
			go func() { result <- serve(ctx, server, listener, grace, drain) }()
			clientDone := make(chan error, 1)
			go func() {
				client := http.Client{Timeout: 3 * time.Second}
				resp, err := client.Get("http://" + server.Addr + "/status")
				if err == nil {
					defer resp.Body.Close()
					var body []byte
					body, err = io.ReadAll(resp.Body)
					if err == nil && string(body) != "complete" {
						err = errors.New("incomplete response")
					}
				}
				clientDone <- err
			}()
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()

			var request context.Context
			select {
			case request = <-started:
			case err := <-clientDone:
				t.Fatalf("request ended before reaching handler: %v", err)
			}
			stopTime := time.Now()
			cancel()
			select {
			case <-stopping:
			case <-time.After(2 * time.Second):
				t.Fatal("listener shutdown did not start")
			}
			if mode == "graceful" {
				select {
				case <-request.Done():
					t.Fatal("parent cancellation interrupted the request")
				case err := <-result:
					t.Fatalf("returned before handler completed: %v", err)
				case <-time.After(25 * time.Millisecond):
				}
				unblock()
			} else {
				select {
				case <-request.Done():
					if time.Since(stopTime) < grace {
						t.Fatal("forced cancellation before grace deadline")
					}
				case <-time.After(2 * time.Second):
					t.Fatal("forced close did not cancel the request")
				}
				if mode == "forced" {
					select {
					case err := <-result:
						t.Fatalf("returned before canceled handler could unwind: %v", err)
					case <-time.After(25 * time.Millisecond):
					}
					unblock()
				}
			}

			select {
			case err := <-result:
				if mode == "graceful" && err != nil {
					t.Fatal(err)
				}
				if mode != "graceful" && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("lost graceful shutdown timeout: %v", err)
				}
				// A responsive handler drained after forced cancellation. Only the
				// graceful timeout should be reported, with no close or drain error.
				if mode == "forced" && err.Error() != context.DeadlineExceeded.Error() {
					t.Fatalf("unexpected additional shutdown error: %v", err)
				}
				if mode == "unresponsive" {
					if !strings.Contains(err.Error(), "handlers did not exit") {
						t.Fatalf("missing forced drain error: %v", err)
					}
					unblock()
				}
			case <-time.After(2 * time.Second):
				t.Fatal("shutdown did not return within its budget")
			}
			<-finished
			if err := <-clientDone; (err == nil) != (mode == "graceful") {
				t.Fatalf("unexpected client outcome: %v", err)
			}
		})
	}
}

func TestRunReturnsBindErrorWithoutCancellation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := Bind(ctx, &http.Server{Addr: listener.Addr().String()}); err == nil || ctx.Err() != nil {
		t.Fatalf("expected immediate bind failure, got %v (context: %v)", err, ctx.Err())
	}
}

func TestBoundServeCleanup(t *testing.T) {
	if shutdownTimeout != 3*time.Second || forcedDrainTimeout != time.Second {
		t.Fatalf("shutdown budgets: %v, %v", shutdownTimeout, forcedDrainTimeout)
	}
	failed := errors.New("cleanup failed")
	for _, tc := range []struct {
		name string
		hook bool
		want error
	}{
		{"without hook", false, nil}, {"successful hook", true, nil}, {"failed hook", true, failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &http.Server{Addr: "127.0.0.1:0"}
			b, err := Bind(t.Context(), srv)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			if tc.hook {
				b.AfterServe = func() error { calls++; return tc.want }
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			err = b.Serve(ctx)
			if !errors.Is(err, tc.want) || (tc.hook && calls != 1) {
				t.Fatalf("Serve returned %v, cleanup called %d times", err, calls)
			}
			if tc.want != nil && !strings.Contains(err.Error(), srv.Addr) {
				t.Fatalf("missing listener address: %v", err)
			}
		})
	}
}
