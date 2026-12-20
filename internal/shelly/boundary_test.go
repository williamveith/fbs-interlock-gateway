package shelly

import (
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/testutil"
)

func TestTLSFileFailures(t *testing.T) {
	if err := ValidateTLSConfig(config.ShellyTLSConfig{}); err != nil {
		t.Fatal(err)
	}
	cfg := testutil.WriteTLSConfig(t, t.TempDir())
	if err := ValidateTLSConfig(cfg); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	for _, field := range []string{"server CA", "client certificate", "client key"} {
		broken := cfg
		switch field {
		case "server CA":
			broken.ServerCAFile = missing
		case "client certificate":
			broken.ClientCertFile = missing
		case "client key":
			broken.ClientKeyFile = missing
		}
		if err := ValidateTLSConfig(broken); err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("%s: %v", field, err)
		}
	}
}

func TestCertificateFailuresAreTerminal(t *testing.T) {
	for _, cause := range []error{x509.UnknownAuthorityError{Cert: &x509.Certificate{}}, x509.HostnameError{Certificate: &x509.Certificate{}, Host: "device.test"}} {
		err := &transportError{host: "device.test", phase: "tls", cause: cause}
		if shouldRetryStatus(t.Context(), err) || !strings.Contains(err.Error(), "host=device.test phase=tls") {
			t.Fatalf("unexpected error treatment: %v", err)
		}
	}
}

func TestMalformedResponseFields(t *testing.T) {
	req, err := http.NewRequest("GET", "https://device.test/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := &http.Response{Request: req, Header: http.Header{"Location": {"%"}}}
	if got := redirectReason(resp); got != "invalid Location header" {
		t.Fatal(got)
	}
	if _, ok := decodeDigestChallengeValue("\"broken\\\""); ok {
		t.Fatal("accepted dangling escape")
	}
	if h, err := (*digestSession)(nil).nextAuthorizationHeader("GET", "/", "user", "password"); err == nil || h != "" {
		t.Fatalf("header %q, err %v", h, err)
	}
}

func TestRebootSuppressedForUnknownOrBusyDevice(t *testing.T) {
	c := NewClient(time.Second)
	cause := errors.New("test failure")
	c.scheduleReboot(config.Tool{IP: " "}, cause)
	if len(c.recoveryByIP) != 0 {
		t.Fatal("scheduled empty host")
	}
	tool := config.Tool{IP: "192.0.2.1"}
	c.recoveryByIP[tool.IP] = recoveryState{inFlight: true}
	c.scheduleReboot(tool, cause)
	if state := c.recoveryByIP[tool.IP]; !state.inFlight || !state.lastAttempt.IsZero() {
		t.Fatal("duplicate reboot changed active recovery")
	}
}

func TestOperationsRejectMissingHost(t *testing.T) {
	c := NewClient(time.Second)
	tool := config.Tool{}
	_, get := c.GetStatus(t.Context(), tool)
	for name, err := range map[string]error{"get": get, "set": c.Set(t.Context(), tool, true), "reboot": c.Reboot(t.Context(), tool)} {
		if err == nil || !strings.Contains(err.Error(), "host is empty") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRejectedChallengesClearSession(t *testing.T) {
	for _, challenge := range []string{"", "Digest realm=\"test\""} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("WWW-Authenticate", challenge)
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()
		c := NewClient(time.Second)
		state := new(deviceAuthState)
		resp, err := c.doAuthenticatedGETLocked(t.Context(), state, srv.URL, "test", "test")
		if resp != nil || err == nil || state.session != nil {
			t.Fatalf("challenge %q: response=%v, error=%v", challenge, resp, err)
		}
	}
}

func TestInvalidRequestURLWithAndWithoutSession(t *testing.T) {
	c := NewClient(time.Second)
	for _, session := range []*digestSession{nil, {createdAt: time.Now()}} {
		state := &deviceAuthState{session: session}
		resp, err := c.doAuthenticatedGETLocked(t.Context(), state, "http://%", "test", "test")
		if resp != nil || err == nil || !strings.Contains(err.Error(), "escape") {
			t.Fatalf("bad URL: %v, %v", resp, err)
		}
	}
}
