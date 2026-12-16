package shelly

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func toolForServer(server *httptest.Server) config.Tool {
	return config.Tool{
		InterlockName: "EQU-TEST-01",
		IP:            strings.TrimPrefix(server.URL, "http://"),
		Port:          8081,
		SwitchID:      0,
		Enabled:       true,
	}
}

func TestClientGetStatusAndSetWithoutAuthentication(t *testing.T) {
	var setValue string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rpc/Switch.GetStatus":
			fmt.Fprint(w, `{"id":0,"output":true}`)
		case "/rpc/Switch.Set":
			setValue = r.URL.Query().Get("on")
			fmt.Fprint(w, `{"was_on":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient(time.Second)
	tool := toolForServer(server)

	status, err := client.GetStatus(context.Background(), tool)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Output {
		t.Fatal("status output = false, want true")
	}

	if err := client.Set(context.Background(), tool, false); err != nil {
		t.Fatal(err)
	}
	if setValue != "false" {
		t.Fatalf("set value = %q, want false", setValue)
	}
}

func TestClientRetriesWithDigestAuthorization(t *testing.T) {
	var requests atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="shelly", nonce="nonce", algorithm=SHA-256, qop="auth"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			t.Fatalf("Authorization = %q", r.Header.Get("Authorization"))
		}
		fmt.Fprint(w, `{"id":0,"output":false}`)
	}))
	defer server.Close()

	username := "admin"
	password := "password"
	tool := toolForServer(server)
	tool.Username = &username
	tool.Password = &password

	client := NewClient(time.Second)
	if _, err := client.GetStatus(context.Background(), tool); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, want 2", requests.Load())
	}
}

func TestClientRejectsInvalidStatusJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{not-json}`)
	}))
	defer server.Close()

	client := NewClient(time.Second)
	if _, err := client.GetStatus(context.Background(), toolForServer(server)); err == nil {
		t.Fatal("expected JSON decoding error")
	}
}

func TestGetStatusReturnsTypedHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad switch id", http.StatusBadRequest)
	}))
	defer server.Close()

	client := NewClient(time.Second)
	tool := testTool(server)

	_, err := client.GetStatus(context.Background(), tool)
	if err == nil {
		t.Fatal("expected an error")
	}

	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected HTTPError, got %T: %v", err, err)
	}

	if httpErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", httpErr.StatusCode)
	}

	if !IsHTTPStatus(err, http.StatusBadRequest) {
		t.Fatal("expected IsHTTPStatus to match 400")
	}
}

// TestClientRejectsRedirects verifies that every RPC operation fails with the
// original HTTP status rather than contacting or trusting a redirect target.
func TestClientRejectsRedirects(t *testing.T) {
	operations := []struct {
		name string
		run  func(*Client, config.Tool) error
	}{
		{"status", func(c *Client, tool config.Tool) error {
			_, err := c.GetStatus(context.Background(), tool)
			return err
		}},
		{"admin status", func(c *Client, tool config.Tool) error {
			_, err := c.GetStatusAdmin(context.Background(), tool)
			return err
		}},
		{"set on", func(c *Client, tool config.Tool) error {
			return c.Set(context.Background(), tool, true)
		}},
		{"set off", func(c *Client, tool config.Tool) error {
			return c.Set(context.Background(), tool, false)
		}},
		{"reboot", func(c *Client, tool config.Tool) error {
			return c.Reboot(context.Background(), tool)
		}},
	}
	destinations := []struct {
		name     string
		protocol string
		location string
		reason   string
	}{
		{"other host", "https", "https://other.example.test/rpc/Switch.GetStatus?id=0", "hostname changed"},
		{"other port", "https", "https://shelly.example.test:8443/rpc/Switch.GetStatus?id=0", "port changed"},
		{"other path", "http", "/unexpected", "RPC path changed"},
		{"HTTPS downgrade", "https", "http://shelly.example.test/rpc/Switch.GetStatus?id=0", "HTTPS to HTTP"},
		{"HTTPS upgrade", "http", "https://shelly.example.test/rpc/Switch.GetStatus?id=0", "HTTP to HTTPS"},
		{"loopback", "http", "http://127.0.0.1:18090/api/config", "hostname changed"},
		{"same URL", "http", "", "same destination"},
	}
	for _, code := range []int{301, 302, 303, 307, 308} {
		for _, destination := range destinations {
			for _, operation := range operations {
				t.Run(fmt.Sprintf("%d/%s/%s", code, destination.name, operation.name), func(t *testing.T) {
					client := NewClient(time.Second)
					requests := 0
					client.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
						requests++
						if requests > 1 {
							t.Errorf("redirect target was contacted: %s", req.URL)
							return nil, errors.New("unexpected redirected request")
						}
						location := destination.location
						if destination.name == "same URL" {
							location = req.URL.String()
						}
						return &http.Response{
							StatusCode: code,
							Status:     fmt.Sprintf("%d %s", code, http.StatusText(code)),
							Header:     http.Header{"Location": {location}},
							Body:       io.NopCloser(strings.NewReader(`{"id":0,"output":true}`)),
							Request:    req,
						}, nil
					})
					tool := config.Tool{
						InterlockName: "REDIRECT",
						IP:            "shelly.example.test",
						Protocol:      destination.protocol,
						SwitchID:      0,
						Enabled:       true,
					}
					err := operation.run(client, tool)
					if !IsHTTPStatus(err, code) {
						t.Fatalf("expected original HTTP %d error, got %v", code, err)
					}
					prefix := fmt.Sprintf("HTTP %d: Unexpected redirect rejected (", code)
					if !strings.HasPrefix(err.Error(), prefix) || !strings.Contains(err.Error(), destination.reason) {
						t.Fatalf("unexpected redirect diagnostic: %v", err)
					}
					if operation.name == "status" && destination.name == "HTTPS upgrade" {
						want := prefix + "HTTP to HTTPS)"
						if err.Error() != want {
							t.Fatalf("redirect error = %q, want %q", err, want)
						}
					}
					if RequiresReboot(err) {
						t.Fatal("a redirect must not trigger recovery")
					}
					if requests != 1 {
						t.Fatalf("request count = %d, want 1", requests)
					}
				})
			}
		}
	}
}

func TestRedirectDiagnosticDoesNotDiscloseDestination(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "http://shelly.example.test/rpc/Switch.GetStatus?id=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := &http.Response{
		StatusCode: http.StatusMovedPermanently,
		Status:     "301 Moved Permanently",
		Header: http.Header{
			"Location": {"https://user:secret-password@other.example.test:8443/rpc/Switch.Set?token=secret-token"},
		},
		Body:    io.NopCloser(strings.NewReader("secret-body")),
		Request: req,
	}
	defer resp.Body.Close()
	err = responseHTTPError("status", resp)
	want := "HTTP 301: Unexpected redirect rejected (HTTP to HTTPS; hostname changed; port changed; RPC path changed; RPC query changed; URL contains credentials)"
	if !IsHTTPStatus(err, http.StatusMovedPermanently) || err.Error() != want {
		t.Fatalf("unexpected redirect error: %v", err)
	}
}

// Exercise a real HTTP redirect with Digest authentication and verify that
// even the authenticated request never reaches the unintended server.
func TestClientRejectsAuthenticatedRedirect(t *testing.T) {
	var sourceRequests atomic.Int32
	var destinationRequests atomic.Int32

	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		destinationRequests.Add(1)
		fmt.Fprint(w, `{"id":0,"output":true}`)
	}))
	defer destination.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sourceRequests.Add(1)
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="shelly", nonce="nonce", algorithm=SHA-256, qop="auth"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			t.Error("expected a Digest authorization header")
		}
		http.Redirect(w, r, destination.URL+"/rpc/Switch.GetStatus?id=0", http.StatusFound)
	}))
	defer source.Close()

	client := NewClient(time.Second)
	_, err := client.GetStatus(context.Background(), authenticatedTestTool(source))
	if !IsHTTPStatus(err, http.StatusFound) {
		t.Fatalf("expected original HTTP 302 error, got %v", err)
	}
	if got := sourceRequests.Load(); got != 2 {
		t.Fatalf("source request count = %d, want 2 (challenge and authenticated request)", got)
	}
	if got := destinationRequests.Load(); got != 0 {
		t.Fatalf("redirect destination received %d requests, want 0", got)
	}
}

func TestRateLimitSchedulesSingleReboot(t *testing.T) {
	var rebootRequests atomic.Int32
	rebootSeen := make(chan struct{}, 2)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rpc/Switch.GetStatus":
			http.Error(w, "Too many Requests", http.StatusLocked)

		case "/rpc/Shelly.Reboot":
			rebootRequests.Add(1)
			rebootSeen <- struct{}{}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("null"))

		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient(time.Second)
	client.rebootCooldown = time.Hour
	tool := testTool(server)

	_, err := client.GetStatus(context.Background(), tool)
	if !IsHTTPStatus(err, http.StatusLocked) {
		t.Fatalf("expected HTTP 423, got %v", err)
	}

	select {
	case <-rebootSeen:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for reboot request")
	}

	_, err = client.GetStatus(context.Background(), tool)
	if !IsHTTPStatus(err, http.StatusLocked) {
		t.Fatalf("expected second HTTP 423, got %v", err)
	}

	time.Sleep(50 * time.Millisecond)
	if got := rebootRequests.Load(); got != 1 {
		t.Fatalf("expected exactly one reboot request, got %d", got)
	}
}

func TestBadRequestDoesNotScheduleReboot(t *testing.T) {
	var rebootRequests atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rpc/Shelly.Reboot" {
			rebootRequests.Add(1)
			_, _ = w.Write([]byte("null"))
			return
		}

		http.Error(w, "invalid argument", http.StatusBadRequest)
	}))
	defer server.Close()

	client := NewClient(time.Second)
	tool := testTool(server)

	_, err := client.GetStatus(context.Background(), tool)
	if !IsHTTPStatus(err, http.StatusBadRequest) {
		t.Fatalf("expected HTTP 400, got %v", err)
	}

	time.Sleep(50 * time.Millisecond)
	if got := rebootRequests.Load(); got != 0 {
		t.Fatalf("expected no reboot request, got %d", got)
	}
}

func testTool(server *httptest.Server) config.Tool {
	return config.Tool{
		InterlockName: "test-tool",
		IP:            server.Listener.Addr().String(),
		SwitchID:      0,
		Enabled:       true,
	}
}

func authenticatedTestTool(server *httptest.Server) config.Tool {
	username := "admin"
	password := "password"
	tool := testTool(server)
	tool.Username = &username
	tool.Password = &password
	return tool
}

func TestDigestNonceIsReusedAndNonceCountIncrements(t *testing.T) {
	var challengeRequests atomic.Int32
	var mu sync.Mutex
	var nonceCounts []int

	ncPattern := regexp.MustCompile(`\bnc=([0-9a-fA-F]{8})\b`)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization := r.Header.Get("Authorization")
		if authorization == "" {
			challengeRequests.Add(1)
			w.Header().Set(
				"WWW-Authenticate",
				`Digest realm="shelly", nonce="nonce-one", algorithm=SHA-256, qop="auth"`,
			)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		match := ncPattern.FindStringSubmatch(authorization)
		if len(match) != 2 {
			t.Errorf("Authorization header missing nonce count: %q", authorization)
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}

		parsed, err := strconv.ParseInt(match[1], 16, 32)
		if err != nil {
			t.Errorf("parse nonce count: %v", err)
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}

		mu.Lock()
		nonceCounts = append(nonceCounts, int(parsed))
		mu.Unlock()

		fmt.Fprint(w, `{"id":0,"output":false}`)
	}))
	defer server.Close()

	client := NewClient(time.Second)
	tool := authenticatedTestTool(server)

	for i := 0; i < 2; i++ {
		if _, err := client.GetStatus(context.Background(), tool); err != nil {
			t.Fatal(err)
		}
	}

	if got := challengeRequests.Load(); got != 1 {
		t.Fatalf("challenge requests = %d, want 1", got)
	}

	mu.Lock()
	defer mu.Unlock()

	if fmt.Sprint(nonceCounts) != "[1 2]" {
		t.Fatalf("nonce counts = %v, want [1 2]", nonceCounts)
	}
}

func TestConcurrentAuthenticatedRequestsUseNonceCountsInOrder(t *testing.T) {
	var mu sync.Mutex
	var nonceCounts []string
	ncPattern := regexp.MustCompile(`\bnc=([0-9a-fA-F]{8})\b`)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization := r.Header.Get("Authorization")
		if authorization == "" {
			w.Header().Set(
				"WWW-Authenticate",
				`Digest realm="shelly", nonce="nonce-one", algorithm=SHA-256, qop="auth"`,
			)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		match := ncPattern.FindStringSubmatch(authorization)
		if len(match) != 2 {
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}

		mu.Lock()
		nonceCounts = append(nonceCounts, match[1])
		mu.Unlock()

		time.Sleep(10 * time.Millisecond)
		fmt.Fprint(w, `{"id":0,"output":false}`)
	}))
	defer server.Close()

	client := NewClient(time.Second)
	tool := authenticatedTestTool(server)

	var wg sync.WaitGroup
	errs := make(chan error, 2)

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := client.GetStatus(context.Background(), tool)
			errs <- err
		}()
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	mu.Lock()
	defer mu.Unlock()

	if strings.Join(nonceCounts, ",") != "00000001,00000002" {
		t.Fatalf("nonce counts = %v, want ordered counts", nonceCounts)
	}
}

func TestTooManyRequestsWaitsRetriesThenSucceeds(t *testing.T) {
	var requests atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestNumber := requests.Add(1)

		switch requestNumber {
		case 1:
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
		case 2:
			w.Header().Set(
				"WWW-Authenticate",
				`Digest realm="shelly", nonce="nonce-one", algorithm=SHA-256, qop="auth"`,
			)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		default:
			fmt.Fprint(w, `{"id":0,"output":true}`)
		}
	}))
	defer server.Close()

	client := NewClient(time.Second)
	client.authenticationThrottleDelay = 5 * time.Millisecond

	status, err := client.GetStatus(
		context.Background(),
		authenticatedTestTool(server),
	)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Output {
		t.Fatal("status output = false, want true")
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("requests = %d, want 3", got)
	}
}

func TestPersistentTooManyRequestsSchedulesAuthenticatedReboot(t *testing.T) {
	var statusRequests atomic.Int32
	rebootSeen := make(chan struct{}, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rpc/Switch.GetStatus":
			statusRequests.Add(1)
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)

		case "/rpc/Shelly.Reboot":
			if r.Header.Get("Authorization") == "" {
				w.Header().Set(
					"WWW-Authenticate",
					`Digest realm="shelly", nonce="reboot-nonce", algorithm=SHA-256, qop="auth"`,
				)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}

			rebootSeen <- struct{}{}
			fmt.Fprint(w, `null`)

		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient(time.Second)
	client.authenticationThrottleDelay = 5 * time.Millisecond
	client.rebootCooldown = time.Hour
	tool := authenticatedTestTool(server)

	_, err := client.GetStatus(context.Background(), tool)
	if !IsHTTPStatus(err, http.StatusTooManyRequests) {
		t.Fatalf("expected HTTP 429, got %v", err)
	}

	if got := statusRequests.Load(); got != 2 {
		t.Fatalf("status requests = %d, want 2", got)
	}

	select {
	case <-rebootSeen:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for authenticated reboot request")
	}
}

type mutualTLSTestPKI struct {
	serverCAFile      string
	clientCertFile    string
	clientKeyFile     string
	serverCertificate tls.Certificate
	clientCAPool      *x509.CertPool
}

func TestNewClientWithTLSEmptyConfigPreservesHTTPCompatibility(t *testing.T) {
	client, err := NewClientWithTLS(time.Second, config.ShellyTLSConfig{})
	if err != nil {
		t.Fatalf("NewClientWithTLS() error = %v", err)
	}

	transport, ok := client.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", client.http.Transport)
	}
	if transport.TLSClientConfig != nil {
		t.Fatal("TLSClientConfig should be nil for an empty TLS configuration")
	}
}

func TestNewClientWithTLSRejectsIncompleteConfig(t *testing.T) {
	tests := []struct {
		name      string
		tlsConfig config.ShellyTLSConfig
		wantError string
	}{
		{
			name: "server CA missing",
			tlsConfig: config.ShellyTLSConfig{
				ClientCertFile: "client.crt",
				ClientKeyFile:  "client.key",
			},
			wantError: "server CA file is required",
		},
		{
			name: "client certificate missing",
			tlsConfig: config.ShellyTLSConfig{
				ServerCAFile:  "server-ca.crt",
				ClientKeyFile: "client.key",
			},
			wantError: "client certificate file is required",
		},
		{
			name: "client key missing",
			tlsConfig: config.ShellyTLSConfig{
				ServerCAFile:   "server-ca.crt",
				ClientCertFile: "client.crt",
			},
			wantError: "client key file is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewClientWithTLS(time.Second, tt.tlsConfig)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf(
					"NewClientWithTLS() error = %v, want error containing %q",
					err,
					tt.wantError,
				)
			}
		})
	}
}

func TestNewClientWithTLSLoadsValidFiles(t *testing.T) {
	pki := createMutualTLSTestPKI(t)

	client, err := NewClientWithTLS(
		time.Second,
		config.ShellyTLSConfig{
			ServerCAFile:   pki.serverCAFile,
			ClientCertFile: pki.clientCertFile,
			ClientKeyFile:  pki.clientKeyFile,
		},
	)
	if err != nil {
		t.Fatalf("NewClientWithTLS() error = %v", err)
	}

	transport, ok := client.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", client.http.Transport)
	}
	if transport.TLSClientConfig == nil {
		t.Fatal("TLSClientConfig is nil")
	}
	if transport.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf(
			"MinVersion = %d, want TLS 1.2 (%d)",
			transport.TLSClientConfig.MinVersion,
			tls.VersionTLS12,
		)
	}
	if len(transport.TLSClientConfig.Certificates) != 1 {
		t.Fatalf(
			"client certificates = %d, want 1",
			len(transport.TLSClientConfig.Certificates),
		)
	}
}

func TestNewClientWithTLSRejectsInvalidCA(t *testing.T) {
	pki := createMutualTLSTestPKI(t)
	invalidCA := filepath.Join(t.TempDir(), "invalid-ca.crt")

	if err := os.WriteFile(invalidCA, []byte("not a certificate"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := NewClientWithTLS(
		time.Second,
		config.ShellyTLSConfig{
			ServerCAFile:   invalidCA,
			ClientCertFile: pki.clientCertFile,
			ClientKeyFile:  pki.clientKeyFile,
		},
	)
	if err == nil || !strings.Contains(err.Error(), "no valid certificates") {
		t.Fatalf("NewClientWithTLS() error = %v, want invalid-CA error", err)
	}
}

func TestNewClientWithTLSRejectsMismatchedClientKey(t *testing.T) {
	first := createMutualTLSTestPKI(t)
	second := createMutualTLSTestPKI(t)

	_, err := NewClientWithTLS(
		time.Second,
		config.ShellyTLSConfig{
			ServerCAFile:   first.serverCAFile,
			ClientCertFile: first.clientCertFile,
			ClientKeyFile:  second.clientKeyFile,
		},
	)
	if err == nil || !strings.Contains(err.Error(), "private key does not match") {
		t.Fatalf("NewClientWithTLS() error = %v, want key mismatch error", err)
	}
}

func TestRPCURLUsesConfiguredProtocol(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		want     string
	}{
		{
			name:     "omitted protocol",
			protocol: "",
			want:     "http://shelly.dynamic.utexas.edu/rpc/Switch.GetStatus?id=0",
		},
		{
			name:     "HTTPS protocol",
			protocol: " HTTPS ",
			want:     "https://shelly.dynamic.utexas.edu/rpc/Switch.GetStatus?id=0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := rpcURL(
				config.Tool{
					IP:       "shelly.dynamic.utexas.edu",
					Protocol: tt.protocol,
				},
				"Switch.GetStatus",
				url.Values{"id": []string{"0"}},
			)
			if err != nil {
				t.Fatalf("rpcURL() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("rpcURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRPCURLRejectsInvalidInputs(t *testing.T) {
	tests := []struct {
		name   string
		tool   config.Tool
		method string
	}{
		{
			name:   "empty host",
			tool:   config.Tool{},
			method: "Switch.GetStatus",
		},
		{
			name: "host includes scheme",
			tool: config.Tool{
				IP: "https://shelly.dynamic.utexas.edu",
			},
			method: "Switch.GetStatus",
		},
		{
			name: "empty method",
			tool: config.Tool{
				IP: "shelly.dynamic.utexas.edu",
			},
			method: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := rpcURL(tt.tool, tt.method, nil); err == nil {
				t.Fatal("rpcURL() returned nil error")
			}
		})
	}
}

func TestClientMutualTLSGetStatus(t *testing.T) {
	pki := createMutualTLSTestPKI(t)
	server := newMutualTLSTestServer(t, pki, pki.clientCAPool)
	defer server.Close()

	client, err := NewClientWithTLS(
		time.Second,
		config.ShellyTLSConfig{
			ServerCAFile:   pki.serverCAFile,
			ClientCertFile: pki.clientCertFile,
			ClientKeyFile:  pki.clientKeyFile,
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	tool := config.Tool{
		InterlockName: "EQU-TEST-HTTPS",
		IP:            strings.TrimPrefix(server.URL, "https://"),
		Protocol:      "https",
		Port:          8081,
		SwitchID:      0,
		Enabled:       true,
	}

	status, err := client.GetStatus(context.Background(), tool)
	if err != nil {
		t.Fatalf("GetStatus() error = %v", err)
	}
	if !status.Output {
		t.Fatal("status output = false, want true")
	}
}

func TestClientRejectsUntrustedShellyCertificate(t *testing.T) {
	serverPKI := createMutualTLSTestPKI(t)
	otherPKI := createMutualTLSTestPKI(t)
	server := newMutualTLSTestServer(t, serverPKI, serverPKI.clientCAPool)
	defer server.Close()

	client, err := NewClientWithTLS(
		time.Second,
		config.ShellyTLSConfig{
			ServerCAFile:   otherPKI.serverCAFile,
			ClientCertFile: serverPKI.clientCertFile,
			ClientKeyFile:  serverPKI.clientKeyFile,
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	tool := config.Tool{
		InterlockName: "EQU-UNTRUSTED-SERVER",
		IP:            strings.TrimPrefix(server.URL, "https://"),
		Protocol:      "https",
		SwitchID:      0,
		Enabled:       true,
	}

	if _, err := client.GetStatus(context.Background(), tool); err == nil {
		t.Fatal("expected untrusted Shelly certificate to be rejected")
	}
}

func TestShellyRejectsClientSignedByUntrustedCA(t *testing.T) {
	serverPKI := createMutualTLSTestPKI(t)
	otherPKI := createMutualTLSTestPKI(t)
	server := newMutualTLSTestServer(t, serverPKI, otherPKI.clientCAPool)
	defer server.Close()

	client, err := NewClientWithTLS(
		time.Second,
		config.ShellyTLSConfig{
			ServerCAFile:   serverPKI.serverCAFile,
			ClientCertFile: serverPKI.clientCertFile,
			ClientKeyFile:  serverPKI.clientKeyFile,
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	tool := config.Tool{
		InterlockName: "EQU-UNTRUSTED-CLIENT",
		IP:            strings.TrimPrefix(server.URL, "https://"),
		Protocol:      "https",
		SwitchID:      0,
		Enabled:       true,
	}

	if _, err := client.GetStatus(context.Background(), tool); err == nil {
		t.Fatal("expected Shelly to reject the untrusted client certificate")
	}
}

func newMutualTLSTestServer(
	t *testing.T,
	pki mutualTLSTestPKI,
	clientCAPool *x509.CertPool,
) *httptest.Server {
	t.Helper()

	server := httptest.NewUnstartedServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/rpc/Switch.GetStatus" {
				http.NotFound(w, r)
				return
			}

			fmt.Fprint(w, `{"id":0,"output":true}`)
		},
	))

	server.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{pki.serverCertificate},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCAPool,
	}
	server.StartTLS()

	return server
}

func createMutualTLSTestPKI(t *testing.T) mutualTLSTestPKI {
	t.Helper()

	dir := t.TempDir()
	now := time.Now()

	serverCA, serverCAKey, serverCAPEM := createTestCA(
		t,
		"Test Shelly Server CA",
		now,
	)
	clientCA, clientCAKey, clientCAPEM := createTestCA(
		t,
		"Test Gateway Client CA",
		now,
	)

	serverCertPEM, serverKeyPEM := createTestLeafCertificate(
		t,
		serverCA,
		serverCAKey,
		&x509.Certificate{
			SerialNumber: big.NewInt(2),
			Subject: pkix.Name{
				CommonName: "127.0.0.1",
			},
			NotBefore:   now.Add(-time.Minute),
			NotAfter:    now.Add(time.Hour),
			KeyUsage:    x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		},
	)

	clientCertPEM, clientKeyPEM := createTestLeafCertificate(
		t,
		clientCA,
		clientCAKey,
		&x509.Certificate{
			SerialNumber: big.NewInt(3),
			Subject: pkix.Name{
				CommonName: "fbs-interlock-gateway-test",
			},
			NotBefore:   now.Add(-time.Minute),
			NotAfter:    now.Add(time.Hour),
			KeyUsage:    x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		},
	)

	serverCAFile := filepath.Join(dir, "server-ca.crt")
	clientCertFile := filepath.Join(dir, "gateway-client.crt")
	clientKeyFile := filepath.Join(dir, "gateway-client.key")

	writeTestFile(t, serverCAFile, serverCAPEM, 0644)
	writeTestFile(t, clientCertFile, clientCertPEM, 0644)
	writeTestFile(t, clientKeyFile, clientKeyPEM, 0600)

	serverCertificate, err := tls.X509KeyPair(serverCertPEM, serverKeyPEM)
	if err != nil {
		t.Fatalf("load test server certificate: %v", err)
	}

	clientCAPool := x509.NewCertPool()
	if !clientCAPool.AppendCertsFromPEM(clientCAPEM) {
		t.Fatal("append test client CA")
	}

	return mutualTLSTestPKI{
		serverCAFile:      serverCAFile,
		clientCertFile:    clientCertFile,
		clientKeyFile:     clientKeyFile,
		serverCertificate: serverCertificate,
		clientCAPool:      clientCAPool,
	}
}

func createTestCA(
	t *testing.T,
	commonName string,
	now time.Time,
) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}

	der, err := x509.CreateCertificate(
		rand.Reader,
		template,
		template,
		&key.PublicKey,
		key,
	)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}

	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}

	return certificate, key, pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: der,
	})
}

func createTestLeafCertificate(
	t *testing.T,
	ca *x509.Certificate,
	caKey *ecdsa.PrivateKey,
	template *x509.Certificate,
) ([]byte, []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}

	der, err := x509.CreateCertificate(
		rand.Reader,
		template,
		ca,
		&key.PublicKey,
		caKey,
	)
	if err != nil {
		t.Fatalf("create leaf certificate: %v", err)
	}

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal leaf key: %v", err)
	}

	return pem.EncodeToMemory(&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: der,
		}), pem.EncodeToMemory(&pem.Block{
			Type:  "EC PRIVATE KEY",
			Bytes: keyDER,
		})
}

func writeTestFile(
	t *testing.T,
	path string,
	data []byte,
	mode os.FileMode,
) {
	t.Helper()

	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type timeoutTestError struct{}

func (timeoutTestError) Error() string   { return "temporary timeout" }
func (timeoutTestError) Timeout() bool   { return true }
func (timeoutTestError) Temporary() bool { return true }

func TestGetStatusPerAttemptTimeout(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		callerTimeout, wantDuration time.Duration
		wantAttempts                int
	}{
		{"two full attempts", 10 * time.Second, 6150 * time.Millisecond, 2},
		{"deadline during retry delay", 3100 * time.Millisecond, 3100 * time.Millisecond, 1},
		{"deadline during second attempt", 4 * time.Second, 4 * time.Second, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := NewClient(3 * time.Second)
				attempts := 0
				client.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
					attempts++
					<-req.Context().Done()
					return nil, req.Context().Err()
				})
				ctx, cancel := context.WithTimeout(t.Context(), tc.callerTimeout)
				defer cancel()
				start := time.Now()
				_, err := client.GetStatus(ctx, config.Tool{IP: "device.test"})
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("GetStatus() error = %v, want deadline exceeded", err)
				}
				if elapsed := time.Since(start); elapsed != tc.wantDuration || attempts != tc.wantAttempts {
					t.Fatalf("got %d attempts in %v, want %d in %v", attempts, elapsed, tc.wantAttempts, tc.wantDuration)
				}
			})
		})
	}
}

func TestGetStatusRetriesTransientTransportFailure(t *testing.T) {
	client := NewClient(time.Second)
	client.statusRetryDelay = 0

	var attempts atomic.Int32
	client.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if attempts.Add(1) == 1 {
			return nil, timeoutTestError{}
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"id":0,"output":true}`)),
			Request:    req,
		}, nil
	})

	status, err := client.GetStatus(context.Background(), config.Tool{
		InterlockName: "retry-test",
		IP:            "shelly.example.test",
		SwitchID:      0,
	})
	if err != nil {
		t.Fatalf("GetStatus() error = %v", err)
	}
	if !status.Output {
		t.Fatal("status output = false, want true")
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("attempts = %d, want 2", got)
	}
}

func TestUnauthenticatedRequestsAreSerializedPerDevice(t *testing.T) {
	var active atomic.Int32
	var maximum atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := active.Add(1)
		defer active.Add(-1)

		for {
			observed := maximum.Load()
			if current <= observed || maximum.CompareAndSwap(observed, current) {
				break
			}
		}

		time.Sleep(25 * time.Millisecond)
		fmt.Fprint(w, `{"id":0,"output":false}`)
	}))
	defer server.Close()

	client := NewClient(time.Second)
	tool := toolForServer(server)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := client.GetStatus(context.Background(), tool)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	if got := maximum.Load(); got != 1 {
		t.Fatalf("maximum concurrent device requests = %d, want 1", got)
	}
}

func TestTLSClientSessionCacheIsEnabled(t *testing.T) {
	pki := createMutualTLSTestPKI(t)
	client, err := NewClientWithTLS(
		time.Second,
		config.ShellyTLSConfig{
			ServerCAFile:   pki.serverCAFile,
			ClientCertFile: pki.clientCertFile,
			ClientKeyFile:  pki.clientKeyFile,
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	transport := client.http.Transport.(*http.Transport)
	if transport.TLSClientConfig.ClientSessionCache == nil {
		t.Fatal("ClientSessionCache is nil")
	}
	if transport.ResponseHeaderTimeout <= 0 {
		t.Fatal("ResponseHeaderTimeout must be configured")
	}
	if client.http.Timeout != 0 {
		t.Fatalf("http.Client.Timeout = %s, want 0; operation context owns the deadline", client.http.Timeout)
	}
}

func TestFBSPreemptsActiveAdminStatus(t *testing.T) {
	adminStarted := make(chan struct{})
	releaseFBS := make(chan struct{})

	var requests atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			requestNumber := requests.Add(1)

			switch requestNumber {
			case 1:
				close(adminStarted)

				// Block until the Admin request context is canceled.
				<-r.Context().Done()

			case 2:
				<-releaseFBS
				fmt.Fprint(
					w,
					`{"id":0,"output":true}`,
				)

			default:
				http.Error(
					w,
					"unexpected request",
					http.StatusInternalServerError,
				)
			}
		},
	))
	defer server.Close()

	client := NewClient(time.Second)
	tool := toolForServer(server)

	adminDone := make(chan error, 1)

	go func() {
		_, err := client.GetStatusAdmin(
			context.Background(),
			tool,
		)
		adminDone <- err
	}()

	select {
	case <-adminStarted:
	case <-time.After(time.Second):
		t.Fatal("Admin status request did not start")
	}

	fbsDone := make(chan error, 1)

	go func() {
		_, err := client.GetStatus(
			context.Background(),
			tool,
		)
		fbsDone <- err
	}()

	select {
	case err := <-adminDone:
		if !errors.Is(
			err,
			ErrAdminStatusDeferred,
		) {
			t.Fatalf(
				"Admin error = %v, want ErrAdminStatusDeferred",
				err,
			)
		}

	case <-time.After(time.Second):
		t.Fatal("FBS did not preempt Admin request")
	}

	close(releaseFBS)

	select {
	case err := <-fbsDone:
		if err != nil {
			t.Fatalf("FBS GetStatus() error = %v", err)
		}

	case <-time.After(time.Second):
		t.Fatal("FBS request did not complete")
	}

	if got := requests.Load(); got != 2 {
		t.Fatalf("HTTP requests = %d, want 2", got)
	}
}

func TestAdminStatusDoesNotWaitBehindFBS(t *testing.T) {
	fbsStarted := make(chan struct{})
	releaseFBS := make(chan struct{})

	var requests atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)

			close(fbsStarted)
			<-releaseFBS

			fmt.Fprint(
				w,
				`{"id":0,"output":true}`,
			)
		},
	))
	defer server.Close()

	client := NewClient(time.Second)
	tool := toolForServer(server)

	fbsDone := make(chan error, 1)

	go func() {
		_, err := client.GetStatus(
			context.Background(),
			tool,
		)
		fbsDone <- err
	}()

	select {
	case <-fbsStarted:
	case <-time.After(time.Second):
		t.Fatal("FBS request did not start")
	}

	start := time.Now()

	_, err := client.GetStatusAdmin(
		context.Background(),
		tool,
	)

	elapsed := time.Since(start)

	if !errors.Is(err, ErrAdminStatusDeferred) {
		t.Fatalf(
			"GetStatusAdmin() error = %v, want ErrAdminStatusDeferred",
			err,
		)
	}

	if elapsed > 100*time.Millisecond {
		t.Fatalf(
			"Admin request waited %s behind FBS",
			elapsed,
		)
	}

	if got := requests.Load(); got != 1 {
		t.Fatalf(
			"HTTP requests = %d, want 1; Admin should not reach device",
			got,
		)
	}

	close(releaseFBS)

	select {
	case err := <-fbsDone:
		if err != nil {
			t.Fatalf("FBS GetStatus() error = %v", err)
		}

	case <-time.After(time.Second):
		t.Fatal("FBS request did not complete")
	}
}

// simulatedShellyServerCertificate creates an actual DER-encoded X.509 leaf in
// memory. Using parsed certificates is important: x509.Certificate.Equal
// compares Raw DER bytes, so hand-built certificates with nil Raw would all
// compare equal even when their serial numbers or expiration dates differ.
func simulatedShellyServerCertificate(
	t *testing.T,
	ca *x509.Certificate,
	caKey *ecdsa.PrivateKey,
	hostname string,
	serial int64,
	notBefore, notAfter time.Time,
) *x509.Certificate {
	t.Helper()

	certPEM, _ := createTestLeafCertificate(t, ca, caKey, &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: hostname},
		DNSNames:     []string{hostname},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("decode simulated Shelly leaf PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse simulated Shelly leaf certificate: %v", err)
	}
	if len(cert.Raw) == 0 {
		t.Fatal("simulated certificate has no DER representation")
	}
	return cert
}

// TestGetServerCertificateFromSimulatedTLS exercises the production sendGET
// capture path without connecting to any host, binding a port, or reading a
// device certificate from disk. The RoundTripper supplies a simulated HTTPS
// response with the server's parsed X.509 certificate as peer metadata.
func TestGetServerCertificateFromSimulatedTLS(t *testing.T) {
	const host = "shelly.example.test"
	now := time.Now().UTC().Truncate(time.Second)
	ca, caKey, _ := createTestCA(t, "Test Shelly Server CA", now)
	served := simulatedShellyServerCertificate(
		t, ca, caKey, host, 2, now.Add(-time.Minute), now.Add(time.Hour),
	)

	var requests atomic.Int32
	client := NewClient(time.Second)
	client.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		requests.Add(1)
		if req.URL.Host != host || req.URL.Scheme != "https" {
			return nil, fmt.Errorf("unexpected simulated request URL: %s", req.URL)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"id":0,"output":true}`)),
			Request:    req,
			TLS:        &tls.ConnectionState{PeerCertificates: []*x509.Certificate{served}},
		}, nil
	})
	tool := config.Tool{
		InterlockName: "EQU-TEST-CERT", IP: host,
		Protocol: "https", SwitchID: 0, Enabled: true,
	}

	if _, ok := client.GetServerCertificate(host); ok {
		t.Fatal("certificate should not be cached before a simulated request")
	}

	status, err := client.GetStatus(context.Background(), tool)
	if err != nil {
		t.Fatalf("GetStatus() error = %v", err)
	}
	if !status.Output {
		t.Fatal("GetStatus() output = false, want true")
	}

	got, ok := client.GetServerCertificate(host)
	if !ok {
		t.Fatal("certificate was not cached after a simulated HTTPS response")
	}
	if got.Subject != served.Subject.String() {
		t.Errorf("Subject = %q, want %q", got.Subject, served.Subject.String())
	}
	if got.Issuer != served.Issuer.String() {
		t.Errorf("Issuer = %q, want %q", got.Issuer, served.Issuer.String())
	}
	if got.SerialNumber != served.SerialNumber.String() {
		t.Errorf("SerialNumber = %q, want %q", got.SerialNumber, served.SerialNumber.String())
	}
	if !got.NotBefore.Equal(served.NotBefore) {
		t.Errorf("NotBefore = %s, want %s", got.NotBefore, served.NotBefore)
	}
	if !got.NotAfter.Equal(served.NotAfter) {
		t.Errorf("NotAfter = %s, want %s", got.NotAfter, served.NotAfter)
	}
	if got.ObservedAt.IsZero() || got.ObservedAt.Before(now) {
		t.Errorf("ObservedAt = %s, expected observation after %s", got.ObservedAt, now)
	}

	// Both production and low-priority Admin requests go through sendGET.
	if _, err := client.GetStatusAdmin(context.Background(), tool); err != nil {
		t.Fatalf("GetStatusAdmin() error = %v", err)
	}
	again, ok := client.GetServerCertificate(host)
	if !ok || !again.NotAfter.Equal(served.NotAfter) {
		t.Fatalf("certificate lost or changed after Admin request: %+v, found=%t", again, ok)
	}
	if again.ObservedAt.Before(got.ObservedAt) {
		t.Fatalf("ObservedAt moved backwards: first=%s second=%s", got.ObservedAt, again.ObservedAt)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("simulated HTTP requests = %d, want 2 (no certificate polling)", got)
	}
	if _, ok := client.GetServerCertificate("different-device.example.test"); ok {
		t.Fatal("certificate from one device must not appear under another host")
	}
}

func TestGetServerCertificateAbsentForPlainHTTP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":0,"output":true}`)
	}))
	defer server.Close()

	client := NewClient(time.Second)
	tool := toolForServer(server)

	if _, ok := client.GetServerCertificate(tool.IP); ok {
		t.Fatal("unexpected cached certificate before an HTTP request")
	}
	if _, err := client.GetStatus(context.Background(), tool); err != nil {
		t.Fatalf("HTTP GetStatus() error = %v", err)
	}
	if _, ok := client.GetServerCertificate(tool.IP); ok {
		t.Fatal("plain HTTP must not create a certificate cache entry")
	}
}

func TestGetServerCertificateReflectsServerCertificateRotation(t *testing.T) {
	const host = "shelly.example.test"
	now := time.Now().UTC().Truncate(time.Second)
	ca, caKey, _ := createTestCA(t, "Test Shelly Server CA", now)
	first := simulatedShellyServerCertificate(
		t, ca, caKey, host, 10, now.Add(-time.Minute), now.Add(30*24*time.Hour),
	)
	replacement := simulatedShellyServerCertificate(
		t, ca, caKey, host, 11, now.Add(-time.Minute), now.Add(825*24*time.Hour),
	)
	if first.Equal(replacement) {
		t.Fatal("distinct simulated X.509 certificates compare equal")
	}

	// All requests are simulated. Certificate replacement happens on the
	// third response, without requiring a real TLS connection to close or a
	// server to reload its certificate (both are timing-dependent).
	var requests atomic.Int32
	client := NewClient(time.Second)
	client.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		cert := first
		if requests.Add(1) >= 3 {
			cert = replacement
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"id":0,"output":true}`)),
			Request:    req,
			TLS:        &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}},
		}, nil
	})
	tool := config.Tool{IP: host, Protocol: "https", SwitchID: 0}

	for attempt := int32(1); attempt <= 3; attempt++ {
		if _, err := client.GetStatus(context.Background(), tool); err != nil {
			t.Fatalf("GetStatus() attempt %d: %v", attempt, err)
		}
		info, ok := client.GetServerCertificate(host)
		if !ok {
			t.Fatalf("missing cached certificate on attempt %d", attempt)
		}

		want := first
		if attempt == 3 {
			want = replacement
		}
		if info.SerialNumber != want.SerialNumber.String() || !info.NotAfter.Equal(want.NotAfter) {
			t.Fatalf("attempt %d: cached certificate = %+v, want serial=%s expiry=%s",
				attempt, info, want.SerialNumber, want.NotAfter)
		}
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("simulated HTTP requests = %d, want 3 (no certificate polling)", got)
	}

	// The public getter should return a metadata copy, not a mutable view into
	// the cached x509.Certificate.
	info, ok := client.GetServerCertificate(host)
	if !ok {
		t.Fatal("certificate missing after rotation")
	}
	if info.Subject != replacement.Subject.String() {
		t.Fatalf(
			"cached certificate subject = %q, want %q",
			info.Subject,
			replacement.Subject.String(),
		)
	}
}

func TestGetServerCertificateSkipsResponsesWithoutMatchingTLSIdentity(t *testing.T) {
	host := "shelly.example.test"
	cert := &x509.Certificate{NotAfter: time.Now().Add(24 * time.Hour)}

	tests := []struct {
		name        string
		connection  *tls.ConnectionState
		responseURL string
	}{
		{name: "no TLS state"},
		{name: "TLS without a peer certificate", connection: &tls.ConnectionState{}},
		{
			name:        "redirected to another HTTPS hostname",
			connection:  &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}},
			responseURL: "https://other.example.test/rpc/Switch.GetStatus?id=0",
		},
		{
			name:        "final response uses HTTP",
			connection:  &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}},
			responseURL: "http://shelly.example.test/rpc/Switch.GetStatus?id=0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewClient(time.Second)
			client.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				responseReq := req
				if tt.responseURL != "" {
					redirected, err := http.NewRequest(http.MethodGet, tt.responseURL, nil)
					if err != nil {
						t.Fatalf("construct response request: %v", err)
					}
					responseReq = redirected
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"id":0,"output":true}`)),
					TLS:        tt.connection,
					Request:    responseReq,
				}, nil
			})

			if _, err := client.GetStatus(context.Background(), config.Tool{
				IP: host, Protocol: "https", SwitchID: 0,
			}); err != nil {
				t.Fatalf("GetStatus() error = %v", err)
			}
			if info, ok := client.GetServerCertificate(host); ok {
				t.Fatalf("unexpected certificate entry for rejected TLS response: %+v", info)
			}
		})
	}
}

func TestGetServerCertificateCapturedEvenWhenHTTPSReturnsError(t *testing.T) {
	host := "shelly.example.test"
	expires := time.Now().Add(45 * 24 * time.Hour).UTC().Truncate(time.Second)
	cert := &x509.Certificate{
		Subject:      pkix.Name{CommonName: host},
		SerialNumber: big.NewInt(42),
		NotAfter:     expires,
	}

	client := NewClient(time.Second)
	client.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Status:     "400 Bad Request",
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("invalid switch ID")),
			Request:    req,
			TLS:        &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}},
		}, nil
	})

	_, err := client.GetStatus(context.Background(), config.Tool{IP: host, Protocol: "https"})
	if !IsHTTPStatus(err, http.StatusBadRequest) {
		t.Fatalf("GetStatus() error = %v, want HTTP 400", err)
	}
	info, ok := client.GetServerCertificate(host)
	if !ok || !info.NotAfter.Equal(expires) {
		t.Fatalf("valid TLS peer certificate not cached on HTTP error: %+v, found=%t", info, ok)
	}
}

func TestGetServerCertificateConcurrentReads(t *testing.T) {
	const host = "shelly.example.test"
	expires := time.Now().Add(200 * 24 * time.Hour).UTC().Truncate(time.Second)
	cert := &x509.Certificate{SerialNumber: big.NewInt(99), NotAfter: expires}
	client := NewClient(time.Second)
	client.http.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"id":0,"output":true}`)),
			Request:    req,
			TLS:        &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}},
		}, nil
	})

	tool := config.Tool{IP: host, Protocol: "https"}
	const count = 20
	errCh := make(chan error, 2*count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := client.GetStatus(context.Background(), tool)
			if err != nil {
				errCh <- err
			}
		}()
		go func() {
			defer wg.Done()
			info, ok := client.GetServerCertificate(host)
			if ok && !info.NotAfter.Equal(expires) {
				errCh <- fmt.Errorf("unexpected expiry during concurrent access: %s", info.NotAfter)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
	if info, ok := client.GetServerCertificate(host); !ok || !info.NotAfter.Equal(expires) {
		t.Fatalf("certificate missing after concurrent operations: %+v, found=%t", info, ok)
	}
}

func TestCommandAcknowledgments(t *testing.T) {
	for _, cmd := range []struct {
		name, valid, wrong string
		call               func(*Client, context.Context, config.Tool) error
	}{
		{"Set", `{"was_on":false}`, "null", func(c *Client, ctx context.Context, tool config.Tool) error {
			return c.Set(ctx, tool, true)
		}},
		{"Reboot", "null", `{"was_on":true}`, (*Client).Reboot},
	} {
		padded := cmd.valid + strings.Repeat(" ", maxResponseBodyBytes-len(cmd.valid))
		for _, tc := range []struct {
			name, body      string
			truncate, valid bool
		}{
			{"valid", cmd.valid, false, true},
			{"limit", padded, false, true},
			{"oversized", padded + " ", false, false},
			{"short read despite valid JSON", cmd.valid, true, false},
			{"empty", "", false, false},
			{"malformed", "{", false, false},
			{"wrong result", cmd.wrong, false, false},
			{"missing field", "{}", false, false},
			{"null field", `{"was_on":null}`, false, false},
			{"wrong type", `{"was_on":"false"}`, false, false},
			{"RPC error", `{"was_on":true,"error":{"code":-1}}`, false, false},
			{"trailing JSON", cmd.valid + "{}", false, false},
		} {
			t.Run(cmd.name+"/"+tc.name, func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if tc.truncate {
						w.Header().Set("Content-Length", strconv.Itoa(len(tc.body)+1))
					}
					io.WriteString(w, tc.body)
				}))
				defer server.Close()
				err := cmd.call(NewClient(time.Second), context.Background(), toolForServer(server))
				if (err == nil) != tc.valid || calls.Load() != 1 {
					t.Fatalf("valid=%t, err=%v, calls=%d", tc.valid, err, calls.Load())
				}
				if tc.truncate && !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("lost read failure: %v", err)
				}
			})
		}
		t.Run(cmd.name+"/lost response on reused connection", func(t *testing.T) {
			var calls atomic.Int32
			var first string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/rpc/Switch.GetStatus" {
					first = r.RemoteAddr
					io.WriteString(w, `{"id":0,"output":false}`)
					return
				}
				if calls.Add(1) == 1 {
					if r.RemoteAddr != first {
						t.Error("expected reuse")
					}
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					conn.Close()
					return
				}
				io.WriteString(w, cmd.valid)
			}))
			defer server.Close()
			client := NewClient(time.Second)
			tool := toolForServer(server)
			if _, err := client.GetStatus(context.Background(), tool); err != nil {
				t.Fatal(err)
			}
			if err := cmd.call(client, context.Background(), tool); err == nil || calls.Load() != 1 {
				t.Fatalf("err=%v, calls=%d", err, calls.Load())
			}
		})
	}
}
