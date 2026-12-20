package shelly

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func contractResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestRPCResponseBoundaries(t *testing.T) {
	tool := config.Tool{IP: "device.test", SwitchID: 3}
	c := NewClient(time.Second)
	code, body := 300, "null"
	c.http.Transport = roundTripperFunc(func(*http.Request) (*http.Response, error) { return contractResponse(code, body), nil })
	ctx := t.Context()
	_, err := c.GetStatus(ctx, tool)
	for name, got := range map[string]error{"status": err, "set": c.Set(ctx, tool, true), "reboot": c.Reboot(ctx, tool)} {
		if !IsHTTPStatus(got, 300) {
			t.Errorf("%s: expected HTTP 300, got %v", name, got)
		}
	}
	code = 200
	for _, tc := range []struct {
		reply string
		valid bool
	}{
		{`{"was_on":false,"id":3,"output":true}`, true},
		{`{"was_on":false}`, true},
		{`{"was_on":false,"id":0}`, false},
		{`{"was_on":false,"output":false}`, false},
	} {
		body = tc.reply
		if err := c.Set(ctx, tool, true); (err == nil) != tc.valid {
			t.Errorf("set reply %s: %v", body, err)
		}
	}
	body = `{"id":3,"output":true}`
	data := []byte(body + strings.Repeat(" ", maxResponseBodyBytes-len(body)))
	if got, err := decodeSwitchStatus(data, 3); err != nil || got.ID != 3 || !got.Output {
		t.Fatalf("at limit: %+v %v", got, err)
	}
}

func TestStatusRetryLog(t *testing.T) {
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	c := NewClient(time.Second)
	c.statusRetryDelay = 0
	calls := 0
	c.http.Transport = roundTripperFunc(func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, io.EOF
		}
		return contractResponse(200, `{"id":0,"output":true}`), nil
	})
	if _, err := c.GetStatus(t.Context(), config.Tool{IP: "device.test"}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || !strings.Contains(logs.String(), "shelly_status_retry attempt=2 ") {
		t.Fatalf("calls %d, logs %s", calls, logs.String())
	}
}

func TestRecoveryAtExactCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		defer log.SetOutput(log.Writer())
		log.SetOutput(&logs)
		c := NewClient(time.Second)
		tool := config.Tool{IP: "device.test"}
		c.rebootCooldown = time.Minute
		c.recoveryByIP[tool.IP] = recoveryState{lastAttempt: time.Now().Add(-20 * time.Second)}
		calls := 0
		c.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.Query().Get("delay_ms") != "500" {
				t.Error("wrong reboot delay")
			}
			return contractResponse(200, "null"), nil
		})
		c.scheduleReboot(tool, io.EOF)
		synctest.Wait()
		if calls != 0 || !strings.Contains(logs.String(), "reason=cooldown remaining=40s ") {
			t.Fatalf("expected cooldown, got %s", logs.String())
		}
		time.Sleep(40 * time.Second)
		c.scheduleReboot(tool, io.EOF)
		synctest.Wait()
		if calls != 1 || !strings.Contains(logs.String(), "shelly_reboot_requested delay=500ms") {
			t.Fatalf("expected reboot, got %s", logs.String())
		}
	})
}

func TestAdminBodyPreemption(t *testing.T) {
	c := NewClient(time.Second)
	c.http.Transport = roundTripperFunc(func(*http.Request) (*http.Response, error) { return contractResponse(200, "x"), nil })
	tool := config.Tool{IP: "device.test"}
	resp, err := c.doGETWithPriority(t.Context(), tool, "http://device.test/", &requestOrder{priority: requestPriorityAdmin})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	s := c.authState(deviceKey(tool))
	s.mu.Lock()
	cancel := s.activeAdminCancel
	s.mu.Unlock()
	if cancel == nil {
		t.Fatal("missing admin cancellation")
	}
	cancel(ErrAdminStatusDeferred)
	// A successful read must deliver its data without a synthetic error.
	// The next failing read should report the scheduling cause instead of EOF.
	var buf [1]byte
	if n, err := resp.Body.Read(buf[:]); n != 1 || buf[0] != 'x' || err != nil {
		t.Fatalf("first read: n=%d data=%q error=%v", n, buf, err)
	}
	if n, err := resp.Body.Read(buf[:]); n != 0 || !errors.Is(err, ErrAdminStatusDeferred) {
		t.Fatalf("terminal read: n=%d error=%v", n, err)
	}
}

func TestCanceledFBSWaiterAccounting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newDeviceAuthState()
		<-s.gate
		defer s.release()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { _, _, err := s.acquireFBS(ctx); done <- err }()
		synctest.Wait()
		if s.fbsWaiters != 1 {
			t.Errorf("queued waiters = %d", s.fbsWaiters)
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if s.fbsWaiters != 0 {
			t.Errorf("remaining waiters = %d", s.fbsWaiters)
		}
	})
}

func TestDigestRefreshAndRejection(t *testing.T) {
	const challenge = `Digest realm="unit", nonce="example", qop="auth"`
	for _, name := range []string{" user ", "  "} {
		c := NewClient(time.Second)
		password := "test"
		tool := config.Tool{IP: "device.test", Username: &name, Password: &password}
		state := c.authState(deviceKey(tool))
		session, err := newDigestSession(challenge)
		if err != nil {
			t.Fatal(err)
		}
		session.createdAt = time.Now().Add(-digestSessionMaxAge)
		state.session = session
		var headers []string
		c.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			headers = append(headers, req.Header.Get("Authorization"))
			resp := contractResponse(401, "")
			resp.Header.Set("WWW-Authenticate", challenge)
			return resp, nil
		})
		_, err = c.GetStatus(t.Context(), tool)
		if !IsHTTPStatus(err, 401) || len(headers) != 3 || headers[0] != "" || state.session != nil {
			t.Fatalf("expected one challenge and two rejected attempts, got %d requests, error %v", len(headers), err)
		}
		want := "user"
		if strings.TrimSpace(name) == "" {
			want = "admin"
		}
		for _, h := range headers[1:] {
			if !strings.Contains(h, `username="`+want+`"`) {
				t.Errorf("expected username %q", want)
			}
		}
	}
}
