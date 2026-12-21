package shelly

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func TestClientTransportLimits(t *testing.T) {
	if _, err := newClient(0, config.ShellyTLSConfig{}); err == nil {
		t.Fatal("accepted zero timeout")
	}
	for _, total := range []time.Duration{time.Second, 3 * time.Second, 10 * time.Second} {
		d := newDialer(total)
		if d.Timeout != min(total, 3*time.Second) || d.KeepAlive != 30*time.Second {
			t.Fatalf("dial timeout %s, keepalive %s", d.Timeout, d.KeepAlive)
		}
	}
	c := NewClient(time.Second)
	if c.http.Transport.(*http.Transport).IdleConnTimeout != 90*time.Second || c.authenticationThrottleDelay != 2*time.Second {
		t.Fatal("unexpected idle or throttle timeout")
	}
}

func TestTLSFileSizeBoundary(t *testing.T) {
	const limit = 4 << 20
	path := filepath.Join(t.TempDir(), "cert.pem")
	data := bytes.Repeat([]byte{'x'}, limit)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := readTLSFile(path); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("at limit: %d bytes, %v", len(got), err)
	}
	if err := os.WriteFile(path, append(data, 'x'), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTLSFile(path); err == nil || err.Error() != "expected a regular TLS file of at most 4 MiB" {
		t.Fatalf("expected rejection before read, got %v", err)
	}
}

func TestHTTPErrorFormatting(t *testing.T) {
	for _, tc := range []struct{ operation, status, body, want string }{
		{"", "", "", "shelly request HTTP 400"},
		{" set ", " 400 Bad Request ", " reason ", "shelly set HTTP 400: 400 Bad Request: reason"},
		{"set", "400 Bad Request", "400 BAD REQUEST", "shelly set HTTP 400: 400 Bad Request"},
		{"set", "400 Bad Request", "bad request", "shelly set HTTP 400: 400 Bad Request"},
		{"set", "400 Bad Request", "", "shelly set HTTP 400: 400 Bad Request"},
	} {
		e := &HTTPError{Operation: tc.operation, StatusCode: 400, Status: tc.status, Body: tc.body}
		if got := e.Error(); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
	for _, tc := range []struct {
		reader io.Reader
		want   string
	}{
		{strings.NewReader("detail"), "detail"},
		{errorReaderForHTTP{}, "failed to read error response: unexpected EOF"},
	} {
		e := responseHTTPError("set", &http.Response{StatusCode: 400, Body: io.NopCloser(tc.reader)})
		if got := e.(*HTTPError).Body; got != tc.want {
			t.Errorf("body %q, want %q", got, tc.want)
		}
	}
	drainAndClose(nil)
	drainAndClose(&http.Response{})
}

type errorReaderForHTTP struct{}

func (errorReaderForHTTP) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestRedirectDescriptions(t *testing.T) {
	r := &http.Response{Header: http.Header{"Location": {"https://device/"}}}
	if got := redirectReason(r); got != "original destination unavailable" {
		t.Fatal(got)
	}
	for _, tc := range []struct{ from, to, want string }{
		{"http://device/", "ftp://device/", "protocol changed"},
		{"https://device/", "ftp://device/", "protocol changed"},
		{"http://device:8080/", "https://device/", "HTTP to HTTPS; port changed"},
		{"https://device/", "http://device:8080/", "HTTPS to HTTP; port changed"},
		{"http://device/", "http://device:80/", "same destination"},
		{"http://device/", "https://device/", "HTTP to HTTPS"},
	} {
		u, err := url.Parse(tc.from)
		if err != nil {
			t.Fatal(err)
		}
		r.Request = &http.Request{URL: u}
		r.Header.Set("Location", tc.to)
		if got := redirectReason(r); got != tc.want {
			t.Errorf("%s to %s: %q, want %q", tc.from, tc.to, got, tc.want)
		}
	}
}

func TestStatusRetryClassification(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, err := range []error{io.EOF, io.ErrUnexpectedEOF, syscall.ECONNRESET, syscall.ECONNREFUSED, syscall.EPIPE} {
		if !shouldRetryStatus(t.Context(), err) || shouldRetryStatus(ctx, err) {
			t.Errorf("wrong retry decision for %v", err)
		}
	}
	if got := FailureFields(&net.DNSError{IsTimeout: true}); got != "timeout" {
		t.Fatal(got)
	}
	timing := newRequestTiming()
	trace := timing.trace()
	first := errors.New("first connection")
	trace.ConnectDone("tcp", "", first)
	trace.ConnectDone("tcp", "", io.EOF)
	trace.ConnectDone("tcp", "", nil)
	if timing.connectErr != first {
		t.Fatal("lost first connection error")
	}
	if _, err := requestURI("http://invalid/%zz"); err == nil {
		t.Fatal("accepted malformed URI")
	}
}

func TestDigestSessionBoundaries(t *testing.T) {
	const challenge = `Digest realm="unit", nonce="example", opaque="token"`
	h, err := buildDigestAuthHeader("GET", "/", "user", "test", challenge)
	if err != nil || !strings.HasPrefix(h, `Digest username="user", realm="unit", nonce="example", uri="/", algorithm=SHA-256, response="`) || !strings.HasSuffix(h, `", opaque="token"`) {
		t.Fatalf("incomplete Digest header with opaque parameter: %v", err)
	}
	if _, err := newDigestSession(challenge + `, qop="unsupported"`); err == nil {
		t.Fatal("accepted unsupported qop")
	}
	if v, ok := decodeDigestChallengeValue(`""`); !ok || v != "" {
		t.Fatal("empty quoted value rejected")
	}
	now := time.Now()
	var empty *digestSession
	if !empty.expired(now) {
		t.Fatal("nil session considered fresh")
	}
	s := &digestSession{createdAt: now}
	if s.expired(now.Add(digestSessionMaxAge-time.Nanosecond)) || !s.expired(now.Add(digestSessionMaxAge)) {
		t.Fatal("incorrect age limit")
	}
	s.nonceCount = maxDigestNonceCount - 1
	if s.expired(now) {
		t.Fatal("premature nonce expiry")
	}
	s.nonceCount++
	if !s.expired(now) {
		t.Fatal("nonce limit ignored")
	}
}
