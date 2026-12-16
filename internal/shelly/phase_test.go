package shelly

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http/httptrace"
	"strings"
	"testing"
)

// Drive the trace callbacks directly. No DNS resolver, network or timing
// assumptions are needed to check the diagnostic reported at each failure.
func TestRequestFailurePhases(t *testing.T) {
	for _, phase := range []string{"dns_lookup", "tcp_connect", "tls_handshake", "response_headers", "response_body"} {
		t.Run(phase, func(t *testing.T) {
			const secret = "private-host"
			timing := newRequestTiming()
			trace := timing.trace()
			check := func(cause error) {
				t.Helper()
				err := timing.wrapError(secret, cause)
				fields := FailureFields(err)
				if !errors.Is(err, cause) || !strings.Contains(fields, "phase="+phase+" ") || strings.Contains(fields, secret) {
					t.Fatalf("incorrect or sensitive diagnostics: %q", fields)
				}
			}
			failed := errors.New(secret)
			switch phase {
			case "dns_lookup":
				trace.DNSStart(httptrace.DNSStartInfo{Host: secret})
				check(context.DeadlineExceeded)
				trace.DNSDone(httptrace.DNSDoneInfo{Err: failed})
			case "tcp_connect":
				trace.ConnectStart("tcp", secret)
				check(context.DeadlineExceeded)
				trace.ConnectDone("tcp", secret, failed)
			case "tls_handshake":
				trace.TLSHandshakeStart()
				check(context.DeadlineExceeded)
				trace.TLSHandshakeDone(tls.ConnectionState{}, failed)
			case "response_headers", "response_body":
				trace.GotConn(httptrace.GotConnInfo{Reused: true})
				if phase == "response_body" {
					trace.GotFirstResponseByte()
				}
			}
			check(failed)
		})
	}
}
