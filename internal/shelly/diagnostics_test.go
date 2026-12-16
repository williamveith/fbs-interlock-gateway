package shelly

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func TestFailureFieldsRedactCauses(t *testing.T) {
	const secret = "sensitive-token"
	timing := newRequestTiming()
	timing.gotConn = time.Now()
	timing.connectionReused = true
	timing.tlsResumed = true
	timeout := timing.wrapError(secret, fmt.Errorf("%s: %w", secret, context.DeadlineExceeded))
	if !errors.Is(timeout, context.DeadlineExceeded) {
		t.Fatal("lost timeout cause")
	}
	_, tooLarge := readRPCResponse(strings.NewReader(strings.Repeat("x", maxResponseBodyBytes+1)), "status")
	for _, tc := range []struct {
		err  error
		want string
	}{
		{timeout, "timeout phase=response_headers elapsed="},
		{&HTTPError{StatusCode: 429, Body: secret, Status: secret}, "device_http device_status=429"},
		{&responseError{"incomplete_response", fmt.Errorf("%s: %w", secret, io.ErrUnexpectedEOF)}, "incomplete_response phase=response_body"},
		{tooLarge, "response_too_large phase=response_body"},
		{fmt.Errorf("%s: %w", secret, context.Canceled), "canceled"},
		{errors.New(secret + "\ninjected"), "device_error"},
	} {
		got := FailureFields(tc.err)
		if !strings.HasPrefix(got, tc.want) || strings.Contains(got, secret) || strings.Contains(got, "\n") {
			t.Errorf("unsafe failure: %q", got)
		}
	}
	if !strings.Contains(FailureFields(timeout), "connection_reused=true tls_resumed=true") {
		t.Fatal("missing transport evidence")
	}
}
