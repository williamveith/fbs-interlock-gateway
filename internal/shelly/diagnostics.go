package shelly

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"
)

// Keep the original cause for retry decisions and callers. Log only the
// phase selected by requestTiming and numeric or Boolean measurements.
type transportError struct {
	host, phase     string
	elapsed         time.Duration
	reused, resumed bool
	cause           error
}

func (e *transportError) Unwrap() error { return e.cause }
func (e *transportError) Error() string {
	return fmt.Sprintf("shelly request host=%s %s: %v", e.host, e.fields(), e.cause)
}
func (e *transportError) fields() string {
	return fmt.Sprintf("phase=%s elapsed=%s connection_reused=%t tls_resumed=%t", e.phase, e.elapsed, e.reused, e.resumed)
}

type responseError struct {
	category string
	error
}

func (e *responseError) Unwrap() error { return e.error }

// FailureFields returns a fixed failure category followed by optional safe
// key=value fields. Never interpolate an error message, URL or response here.
func FailureFields(err error) string {
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		return fmt.Sprintf("device_http device_status=%d", httpErr.StatusCode)
	}
	category := "device_error"
	var network net.Error
	var transport *transportError
	var response *responseError
	isTransport := errors.As(err, &transport)
	isResponse := errors.As(err, &response)
	switch {
	case errors.Is(err, context.Canceled):
		category = "canceled"
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout():
		category = "timeout"
	case isTransport:
		category = "transport"
	case isResponse:
		category = response.category
	}
	if isTransport {
		return category + " " + transport.fields()
	}
	if isResponse {
		return category + " phase=response_body"
	}
	return category
}
