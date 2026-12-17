package shelly

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

const (
	maxResponseBodyBytes = 4096
	switchSetMethod      = "Switch.Set"
	rebootMethod         = "Shelly.Reboot"

	authenticationThrottleDelay = 2 * time.Second
	maxAuthenticationAttempts   = 6

	maxStatusAttempts = 2
	statusRetryDelay  = 150 * time.Millisecond

	maxDialTimeout = 3 * time.Second

	rebootDelay           = 500 * time.Millisecond
	rebootRequestTimeout  = 6 * time.Second
	defaultRebootCooldown = 5 * time.Minute
)

type Client struct {
	http             *http.Client
	requestTimeout   time.Duration
	statusRetryDelay time.Duration

	authMu                      sync.Mutex
	authByIP                    map[string]*deviceAuthState
	authenticationThrottleDelay time.Duration

	serverCertificates sync.Map

	recoveryMu     sync.Mutex
	recoveryByIP   map[string]recoveryState
	rebootCooldown time.Duration
}

type requestPriority uint8

const (
	requestPriorityAdmin requestPriority = iota
	requestPriorityFBS
)

// RevisionSource provides the shared status store's nonblocking sequence.
// With a source, zero means no attempt was admitted.
type RevisionSource interface {
	NextRevision() uint64
}

// requestOrder belongs to one synchronous call, including its status retries.
type requestOrder struct {
	priority requestPriority
	source   RevisionSource
	revision uint64
}

type deviceAuthState struct {
	gate    chan struct{}
	session *digestSession

	mu                sync.Mutex
	fbsWaiters        int
	activeAdminCancel context.CancelCauseFunc
}

type releaseOnCloseBody struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (b *releaseOnCloseBody) Close() error {
	defer b.once.Do(b.release)
	return b.ReadCloser.Close()
}

type contextCauseBody struct {
	io.ReadCloser
	ctx context.Context
}

func (b *contextCauseBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && errors.Is(context.Cause(b.ctx), ErrAdminStatusDeferred) {
		return n, ErrAdminStatusDeferred
	}
	return n, err
}

type recoveryState struct {
	inFlight    bool
	lastAttempt time.Time
}

type SwitchStatus struct {
	ID     int  `json:"id"`
	Output bool `json:"output"`
}

// NewClient creates the existing HTTP-capable Shelly client. It remains for
// backward compatibility with current callers and tests.
func NewClient(timeout time.Duration) *Client {
	client, err := newClient(timeout, config.ShellyTLSConfig{})
	if err != nil {
		panic(fmt.Sprintf("initialize Shelly client: %v", err))
	}

	return client
}

func NewClientWithTLS(
	timeout time.Duration,
	tlsConfig config.ShellyTLSConfig,
) (*Client, error) {
	return newClient(timeout, tlsConfig)
}

func newClient(
	timeout time.Duration,
	tlsConfig config.ShellyTLSConfig,
) (*Client, error) {
	if timeout <= 0 {
		return nil, errors.New("shelly request timeout must be greater than zero")
	}

	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   phaseTimeout(timeout, maxDialTimeout),
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   2,
		MaxConnsPerHost:       2,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: time.Second,
	}

	if tlsConfig.Configured() {
		clientTLSConfig, err := loadTLSConfig(tlsConfig)
		if err != nil {
			return nil, err
		}

		transport.TLSClientConfig = clientTLSConfig
	}

	return &Client{
		http: &http.Client{
			Transport: transport,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		requestTimeout:              timeout,
		statusRetryDelay:            statusRetryDelay,
		authByIP:                    make(map[string]*deviceAuthState),
		authenticationThrottleDelay: authenticationThrottleDelay,
		recoveryByIP:                make(map[string]recoveryState),
		rebootCooldown:              defaultRebootCooldown,
	}, nil
}

func (c *Client) GetStatus(
	ctx context.Context,
	tool config.Tool,
) (SwitchStatus, error) {
	result, _, err := c.GetStatusOrdered(ctx, tool, nil)
	return result, err
}

// GetStatusOrdered returns the revision of the last admitted status attempt.
func (c *Client) GetStatusOrdered(ctx context.Context, tool config.Tool, source RevisionSource) (SwitchStatus, uint64, error) {
	order := requestOrder{priority: requestPriorityFBS, source: source}
	result, err := c.getStatus(ctx, tool, &order)
	return result, order.revision, err
}

func (c *Client) GetStatusAdmin(
	ctx context.Context,
	tool config.Tool,
) (SwitchStatus, error) {
	result, _, err := c.GetStatusAdminOrdered(ctx, tool, nil)
	return result, err
}

// GetStatusAdminOrdered retains low priority. Deferred results must be discarded.
func (c *Client) GetStatusAdminOrdered(ctx context.Context, tool config.Tool, source RevisionSource) (SwitchStatus, uint64, error) {
	order := requestOrder{priority: requestPriorityAdmin, source: source}
	result, err := c.getStatus(ctx, tool, &order)
	return result, order.revision, err
}

func (c *Client) getStatus(
	ctx context.Context,
	tool config.Tool,
	order *requestOrder,
) (SwitchStatus, error) {
	requestURL, err := rpcURL(
		tool,
		"Switch.GetStatus",
		url.Values{
			"id": []string{strconv.Itoa(tool.SwitchID)},
		},
	)
	if err != nil {
		return SwitchStatus{}, err
	}

	var lastErr error

	// Each status attempt gets a fresh per-attempt timeout. The retry delay
	// runs on the caller's context, whose deadline limits total operation duration.
	for attempt := 1; attempt <= maxStatusAttempts; attempt++ {
		attemptCtx, cancel := context.WithTimeout(
			ctx,
			c.requestTimeout,
		)

		status, err := c.getStatusOnceWithPriority(
			attemptCtx,
			tool,
			requestURL,
			order,
		)

		cancel()

		if err == nil {
			return status, nil
		}

		lastErr = err

		if attempt == maxStatusAttempts ||
			!shouldRetryStatus(ctx, err) {
			return SwitchStatus{}, err
		}

		log.Printf(
			"port=%d shelly_status_retry attempt=%d failure=%s",
			tool.Port,
			attempt+1,
			FailureFields(err),
		)

		if err := waitForContext(
			ctx,
			c.statusRetryDelay,
		); err != nil {
			return SwitchStatus{}, fmt.Errorf(
				"wait before Shelly status retry: %w",
				err,
			)
		}
	}

	return SwitchStatus{}, lastErr
}

func (c *Client) getStatusOnceWithPriority(
	ctx context.Context,
	tool config.Tool,
	requestURL string,
	order *requestOrder,
) (SwitchStatus, error) {
	var status SwitchStatus

	resp, err := c.doGETWithPriority(ctx, tool, requestURL, order)
	if err != nil {
		return status, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := responseHTTPError("status", resp)
		c.handleHTTPError(tool, order.priority, err)
		return status, err
	}

	body, err := readRPCResponse(resp.Body, "status")
	if err != nil {
		return status, err
	}
	result, err := decodeSwitchStatus(body, tool.SwitchID)
	if err != nil {
		return status, &responseError{"invalid_response", err}
	}
	return result, nil
}

// Read one extra byte to distinguish a complete response at the limit from
// a valid JSON prefix followed by more data.
func readRPCResponse(r io.Reader, operation string) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxResponseBodyBytes+1))
	if err != nil {
		return nil, &responseError{"incomplete_response", fmt.Errorf("read Shelly %s response: %w", operation, err)}
	}
	if len(body) > maxResponseBodyBytes {
		return nil, &responseError{"response_too_large", fmt.Errorf("shelly %s response exceeds %d bytes", operation, maxResponseBodyBytes)}
	}
	return body, nil
}

// decodeSwitchStatus rejects incomplete, oversized, or contradictory Shelly
// responses instead of silently interpreting omitted JSON fields as false/0.
// Unknown fields remain allowed for compatibility across firmware versions.
func decodeSwitchStatus(body []byte, expectedID int) (SwitchStatus, error) {
	if len(body) > maxResponseBodyBytes {
		return SwitchStatus{}, fmt.Errorf("shelly status response exceeds %d bytes", maxResponseBodyBytes)
	}

	var response switchReply
	if err := json.Unmarshal(body, &response); err != nil {
		return SwitchStatus{}, errors.New("invalid Shelly status response")
	}
	if !response.ID.set || !response.Output.set {
		return SwitchStatus{}, errors.New("shelly status response missing id or output")
	}
	if response.ID.value != expectedID {
		return SwitchStatus{}, fmt.Errorf(
			"shelly status response switch ID %d does not match requested ID %d",
			response.ID.value, expectedID,
		)
	}

	return SwitchStatus{ID: response.ID.value, Output: response.Output.value}, nil
}

// encoding/json normally overwrites repeated fields. Value fields with a
// custom decoder see each occurrence (including null and case aliases).
// Unknown telemetry is skipped by the same bounded pass over the object.
type switchReply struct {
	ID     rpcID      `json:"id"`
	Output rpcBool    `json:"output"`
	WasOn  rpcBool    `json:"was_on"`
	Error  rpcFailure `json:"error"`
	Code   rpcFailure `json:"code"`
}

// Reject error indicators even when their value is null. The contents of
// device errors are untrusted and need neither copying nor logging.
type rpcFailure struct{}

func (*rpcFailure) UnmarshalJSON([]byte) error {
	return errors.New("unexpected RPC error indicator")
}

type rpcID struct {
	value int
	set   bool
}

type rpcBool struct {
	value bool
	set   bool
}

// The outer decoder validates JSON syntax. Parse the scalar tokens directly
// to avoid allocating a second JSON decoder for each decision field.
func (id *rpcID) UnmarshalJSON(data []byte) error {
	n, err := strconv.Atoi(string(data))
	if id.set || err != nil || n < 0 {
		return errors.New("invalid or duplicate Shelly switch ID")
	}
	id.value, id.set = n, true
	return nil
}

func (b *rpcBool) UnmarshalJSON(data []byte) error {
	if b.set {
		return errors.New("duplicate Shelly boolean field")
	}
	switch string(data) {
	case "true":
		b.value = true
	case "false":
		b.value = false
	default:
		return errors.New("expected a Shelly boolean")
	}
	b.set = true
	return nil
}

func (c *Client) Set(ctx context.Context, tool config.Tool, on bool) error {
	_, err := c.SetOrdered(ctx, tool, on, nil)
	return err
}

// SetOrdered returns the admitted command's revision even if the RPC fails.
func (c *Client) SetOrdered(ctx context.Context, tool config.Tool, on bool, source RevisionSource) (uint64, error) {
	order := requestOrder{priority: requestPriorityFBS, source: source}
	err := c.set(ctx, tool, on, &order)
	return order.revision, err
}

func (c *Client) set(ctx context.Context, tool config.Tool, on bool, order *requestOrder) error {
	ctx, cancel := c.withRequestTimeout(ctx)
	defer cancel()

	requestURL, err := rpcURL(
		tool,
		switchSetMethod,
		url.Values{
			"id": []string{strconv.Itoa(tool.SwitchID)},
			"on": []string{strconv.FormatBool(on)},
		},
	)
	if err != nil {
		return err
	}

	resp, err := c.doGETWithPriority(ctx, tool, requestURL, order)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := responseHTTPError("set", resp)
		c.handleHTTPError(tool, order.priority, err)
		return err
	}

	body, err := readRPCResponse(resp.Body, "set")
	if err != nil {
		return err
	}
	// was_on describes the previous state, not independent confirmation of the new output.
	var result switchReply
	if json.Unmarshal(body, &result) != nil || !result.WasOn.set ||
		(result.ID.set && result.ID.value != tool.SwitchID) ||
		(result.Output.set && result.Output.value != on) {
		return &responseError{"invalid_response", errors.New("invalid Shelly Switch.Set acknowledgment")}
	}
	return nil
}

func (c *Client) Reboot(ctx context.Context, tool config.Tool) error {
	ctx, cancel := c.withRequestTimeout(ctx)
	defer cancel()

	requestURL, err := rpcURL(
		tool,
		rebootMethod,
		url.Values{
			"delay_ms": []string{strconv.FormatInt(rebootDelay.Milliseconds(), 10)},
		},
	)
	if err != nil {
		return err
	}

	resp, err := c.doGETWithPriority(ctx, tool, requestURL, &requestOrder{priority: requestPriorityFBS})
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return responseHTTPError("reboot", resp)
	}

	body, err := readRPCResponse(resp.Body, "reboot")
	if err != nil {
		return err
	}
	if !bytes.Equal(bytes.Trim(body, " \r\n\t"), []byte("null")) {
		return &responseError{"invalid_response", errors.New("invalid Shelly.Reboot acknowledgment")}
	}
	return nil
}

func (c *Client) handleHTTPError(tool config.Tool, priority requestPriority, err error) {
	// Only production requests may initiate recovery. Diagnostics must
	// neither reboot a device nor consume its recovery cooldown.
	if priority != requestPriorityFBS || !RequiresReboot(err) {
		return
	}

	if IsAuthenticationThrottled(err) {
		log.Printf(
			"port=%d shelly_authentication_throttled action=reboot_after_retry failure=%s",
			tool.Port,
			FailureFields(err),
		)
	}

	c.scheduleReboot(tool, err)
}

func (c *Client) scheduleReboot(tool config.Tool, cause error) {
	deviceKey := strings.TrimSpace(tool.IP)
	if deviceKey == "" {
		return
	}

	now := time.Now()

	c.recoveryMu.Lock()
	state := c.recoveryByIP[deviceKey]

	if state.inFlight {
		c.recoveryMu.Unlock()
		log.Printf(
			"port=%d shelly_reboot_suppressed reason=in_flight failure=%s",
			tool.Port,
			FailureFields(cause),
		)
		return
	}

	if !state.lastAttempt.IsZero() && now.Sub(state.lastAttempt) < c.rebootCooldown {
		remaining := c.rebootCooldown - now.Sub(state.lastAttempt)
		c.recoveryMu.Unlock()
		log.Printf(
			"port=%d shelly_reboot_suppressed reason=cooldown remaining=%s failure=%s",
			tool.Port,
			remaining.Round(time.Second),
			FailureFields(cause),
		)
		return
	}

	state.inFlight = true
	state.lastAttempt = now
	c.recoveryByIP[deviceKey] = state
	c.recoveryMu.Unlock()

	log.Printf(
		"port=%d shelly_reboot_scheduled failure=%s",
		tool.Port,
		FailureFields(cause),
	)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), rebootRequestTimeout)
		defer cancel()

		err := c.Reboot(ctx, tool)

		c.recoveryMu.Lock()
		state := c.recoveryByIP[deviceKey]
		state.inFlight = false
		c.recoveryByIP[deviceKey] = state
		c.recoveryMu.Unlock()

		if err != nil {
			log.Printf(
				"port=%d shelly_reboot_failed failure=%s",
				tool.Port,
				FailureFields(err),
			)
			return
		}

		log.Printf(
			"port=%d shelly_reboot_requested delay=%s",
			tool.Port,
			rebootDelay,
		)
	}()
}

func responseHTTPError(operation string, resp *http.Response) error {
	// Redirects are never valid Shelly RPC responses. Preserve their HTTP
	// status but describe the rejected destination change without displaying
	// untrusted Location values or redirect response bodies.
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return &HTTPError{
			Operation:      operation,
			StatusCode:     resp.StatusCode,
			Status:         resp.Status,
			RedirectReason: redirectReason(resp),
		}
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if readErr != nil {
		body = []byte(fmt.Sprintf("failed to read error response: %v", readErr))
	}

	return &HTTPError{
		Operation:  operation,
		StatusCode: resp.StatusCode,
		Status:     resp.Status,
		Body:       string(body),
	}
}

// redirectReason reports only fixed descriptions, never the raw destination,
// which might contain credentials, sensitive query values, or hostile text.
func redirectReason(resp *http.Response) string {
	if resp.Header.Get("Location") == "" {
		return "missing Location header"
	}
	if resp.Request == nil || resp.Request.URL == nil {
		return "original destination unavailable"
	}

	target, err := resp.Location()
	if err != nil {
		return "invalid Location header"
	}

	origin := resp.Request.URL
	var changes []string
	schemeChanged := !strings.EqualFold(origin.Scheme, target.Scheme)
	if schemeChanged {
		switch {
		case strings.EqualFold(origin.Scheme, "http") && strings.EqualFold(target.Scheme, "https"):
			changes = append(changes, "HTTP to HTTPS")
		case strings.EqualFold(origin.Scheme, "https") && strings.EqualFold(target.Scheme, "http"):
			changes = append(changes, "HTTPS to HTTP")
		default:
			changes = append(changes, "protocol changed")
		}
	}
	if !strings.EqualFold(origin.Hostname(), target.Hostname()) {
		changes = append(changes, "hostname changed")
	}
	// The natural change from port 80 to 443 (or vice versa) is already
	// represented by the protocol description. Report other port changes.
	if effectiveRedirectPort(origin) != effectiveRedirectPort(target) &&
		(!schemeChanged || origin.Port() != "" || target.Port() != "") {
		changes = append(changes, "port changed")
	}
	if origin.EscapedPath() != target.EscapedPath() {
		changes = append(changes, "RPC path changed")
	}
	if origin.RawQuery != target.RawQuery || origin.ForceQuery != target.ForceQuery {
		changes = append(changes, "RPC query changed")
	}
	if target.User != nil {
		changes = append(changes, "URL contains credentials")
	}
	if len(changes) == 0 {
		return "same destination"
	}
	return strings.Join(changes, "; ")
}

func effectiveRedirectPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func (c *Client) doGETWithPriority(
	ctx context.Context,
	tool config.Tool,
	requestURL string,
	order *requestOrder,
) (*http.Response, error) {
	state := c.authState(deviceKey(tool))

	requestCtx, release, err := state.acquireRequest(ctx, order.priority)
	if err != nil {
		return nil, fmt.Errorf(
			"wait for Shelly request slot: %w",
			err,
		)
	}

	// This is the ordering point for both reads and commands. A retry
	// reacquires the slot and supersedes its previous attempt. Allocate only
	// the revision here. Publishing to the store never holds the device gate.
	if order.source != nil {
		order.revision = order.source.NextRevision()
	}

	var resp *http.Response

	if tool.Password == nil ||
		strings.TrimSpace(*tool.Password) == "" {
		resp, err = c.doUnauthenticatedGET(
			requestCtx,
			requestURL,
		)
	} else {
		username := "admin"

		if tool.Username != nil &&
			strings.TrimSpace(*tool.Username) != "" {
			username = strings.TrimSpace(*tool.Username)
		}

		resp, err = c.doAuthenticatedGETLocked(
			requestCtx,
			state,
			requestURL,
			username,
			*tool.Password,
		)
	}

	if err != nil {
		release()
		return nil, requestError(requestCtx, err)
	}

	if resp == nil {
		release()
		return nil, errors.New(
			"shelly HTTP client returned a nil response",
		)
	}

	if resp.Body == nil {
		resp.Body = http.NoBody
	}

	body := resp.Body
	if order.priority == requestPriorityAdmin {
		body = &contextCauseBody{
			ReadCloser: body,
			ctx:        requestCtx,
		}
	}

	resp.Body = &releaseOnCloseBody{
		ReadCloser: body,
		release:    release,
	}

	return resp, nil
}

func requestError(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), ErrAdminStatusDeferred) {
		return ErrAdminStatusDeferred
	}
	return err
}

func (c *Client) doUnauthenticatedGET(
	ctx context.Context,
	requestURL string,
) (*http.Response, error) {
	for attempt := 0; attempt < 2; attempt++ {
		resp, err := c.sendGET(ctx, requestURL, "")
		if err != nil {
			return nil, err
		}

		if resp.StatusCode != http.StatusTooManyRequests || attempt == 1 {
			return resp, nil
		}

		drainAndClose(resp)

		if err := waitForContext(ctx, c.authenticationThrottleDelay); err != nil {
			return nil, err
		}
	}

	return nil, errors.New("shelly request retry limit exceeded")
}

func (c *Client) doAuthenticatedGETLocked(
	ctx context.Context,
	state *deviceAuthState,
	requestURL string,
	username string,
	password string,
) (*http.Response, error) {
	authenticationFailures := 0
	throttleRetried := false

	for attempt := 0; attempt < maxAuthenticationAttempts; attempt++ {
		if state.session != nil && state.session.expired(time.Now()) {
			state.session = nil
		}

		authorization := ""
		authenticatedRequest := state.session != nil

		if authenticatedRequest {
			uri, err := requestURI(requestURL)
			if err != nil {
				return nil, err
			}

			authorization, err = state.session.nextAuthorizationHeader(
				http.MethodGet,
				uri,
				username,
				password,
			)
			if err != nil {
				state.session = nil
				return nil, err
			}
		}

		resp, err := c.sendGET(ctx, requestURL, authorization)
		if err != nil {
			return nil, err
		}

		switch resp.StatusCode {
		case http.StatusUnauthorized:
			if authenticatedRequest {
				authenticationFailures++
				if authenticationFailures > 1 {
					state.session = nil
					return resp, nil
				}
			}

			challenge := resp.Header.Get("WWW-Authenticate")
			drainAndClose(resp)

			if challenge == "" {
				state.session = nil
				return nil, errors.New(
					"shelly returned 401 but no WWW-Authenticate header",
				)
			}

			session, err := newDigestSession(challenge)
			if err != nil {
				state.session = nil
				return nil, err
			}

			state.session = session
			continue

		case http.StatusTooManyRequests:
			if throttleRetried {
				return resp, nil
			}

			drainAndClose(resp)

			if err := waitForContext(ctx, c.authenticationThrottleDelay); err != nil {
				return nil, err
			}

			throttleRetried = true
			continue

		default:
			return resp, nil
		}
	}

	return nil, errors.New("shelly authentication retry limit exceeded")
}

func (c *Client) authState(deviceKey string) *deviceAuthState {
	c.authMu.Lock()
	defer c.authMu.Unlock()

	state := c.authByIP[deviceKey]
	if state == nil {
		state = newDeviceAuthState()
		c.authByIP[deviceKey] = state
	}

	return state
}

func (c *Client) sendGET(
	ctx context.Context,
	requestURL string,
	authorization string,
) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, err
	}

	if req.URL.Path == "/rpc/"+switchSetMethod || req.URL.Path == "/rpc/"+rebootMethod {
		// These GETs mutate state. An empty, non-rewindable body prevents
		// net/http from replaying them after a reused connection fails.
		req.Body = io.NopCloser(strings.NewReader(""))
	}

	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}

	timing := newRequestTiming()
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), timing.trace()))

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, timing.wrapError(req.URL.Host, err)
	}

	if resp.TLS != nil &&
		len(resp.TLS.PeerCertificates) > 0 &&
		resp.Request != nil &&
		resp.Request.URL.Scheme == "https" &&
		resp.Request.URL.Host == req.URL.Host {

		c.serverCertificates.Store(req.URL.Host, observedServerCertificate{
			certificate: resp.TLS.PeerCertificates[0],
			observedAt:  time.Now().UTC(),
		})
	}

	return resp, nil
}

type observedServerCertificate struct {
	certificate *x509.Certificate
	observedAt  time.Time
}

type ServerCertificateInfo struct {
	Subject      string    `json:"subject"`
	Issuer       string    `json:"issuer"`
	SerialNumber string    `json:"serial_number"`
	NotBefore    time.Time `json:"not_before"`
	NotAfter     time.Time `json:"not_after"`
	ObservedAt   time.Time `json:"observed_at"`
}

func (c *Client) GetServerCertificate(
	host string,
) (ServerCertificateInfo, bool) {
	value, ok := c.serverCertificates.Load(host)
	if !ok {
		return ServerCertificateInfo{}, false
	}

	observation := value.(observedServerCertificate)
	cert := observation.certificate

	return ServerCertificateInfo{
		Subject:      cert.Subject.String(),
		Issuer:       cert.Issuer.String(),
		SerialNumber: cert.SerialNumber.String(),
		NotBefore:    cert.NotBefore,
		NotAfter:     cert.NotAfter,
		ObservedAt:   observation.observedAt,
	}, true
}

func shouldRetryStatus(ctx context.Context, err error) bool {
	if errors.Is(err, ErrAdminStatusDeferred) {
		return false
	}

	if err == nil || ctx.Err() != nil {
		return false
	}

	var certificateError *tls.CertificateVerificationError
	if errors.As(err, &certificateError) {
		return false
	}

	var unknownAuthority x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthority) {
		return false
	}

	var hostnameError x509.HostnameError
	if errors.As(err, &hostnameError) {
		return false
	}

	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return true
	}

	return errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE)
}

func (c *Client) withRequestTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, c.requestTimeout)
}

func phaseTimeout(total time.Duration, maximum time.Duration) time.Duration {
	if total < maximum {
		return total
	}
	return maximum
}

func deviceKey(tool config.Tool) string {
	return config.ToolProtocol(tool) + "://" + strings.TrimSpace(tool.IP)
}

func newDeviceAuthState() *deviceAuthState {
	state := &deviceAuthState{gate: make(chan struct{}, 1)}
	state.gate <- struct{}{}
	return state
}

func (s *deviceAuthState) acquireRequest(
	ctx context.Context,
	priority requestPriority,
) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if priority == requestPriorityAdmin {
		return s.acquireAdmin(ctx)
	}
	return s.acquireFBS(ctx)
}

func (s *deviceAuthState) acquireAdmin(
	ctx context.Context,
) (context.Context, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.fbsWaiters > 0 {
		return nil, nil, ErrAdminStatusDeferred
	}

	select {
	case <-s.gate:
	default:
		return nil, nil, ErrAdminStatusDeferred
	}

	requestCtx, cancel := context.WithCancelCause(ctx)
	s.activeAdminCancel = cancel

	var once sync.Once
	release := func() {
		once.Do(func() {
			s.mu.Lock()
			s.activeAdminCancel = nil
			s.mu.Unlock()

			cancel(nil)
			s.release()
		})
	}

	return requestCtx, release, nil
}

func (s *deviceAuthState) acquireFBS(
	ctx context.Context,
) (context.Context, func(), error) {
	s.mu.Lock()
	s.fbsWaiters++
	cancelAdmin := s.activeAdminCancel
	s.mu.Unlock()

	if cancelAdmin != nil {
		cancelAdmin(ErrAdminStatusDeferred)
	}

	select {
	case <-s.gate:
		s.mu.Lock()
		s.fbsWaiters--
		s.mu.Unlock()
		// Both select cases can become ready while queued. A canceled
		// waiter must hand back the slot without ordering a device result.
		if err := ctx.Err(); err != nil {
			s.release()
			return nil, nil, err
		}
		return ctx, s.release, nil

	case <-ctx.Done():
		s.mu.Lock()
		s.fbsWaiters--
		s.mu.Unlock()
		return nil, nil, ctx.Err()
	}
}

func (s *deviceAuthState) release() {
	s.gate <- struct{}{}
}

type requestTiming struct {
	mu      sync.Mutex
	started time.Time

	dnsStarted time.Time
	dnsDone    time.Time
	dnsErr     error

	connectStarted time.Time
	connectDone    time.Time
	connectErr     error

	tlsStarted time.Time
	tlsDone    time.Time
	tlsErr     error

	gotConn          time.Time
	firstByte        time.Time
	connectionReused bool
	tlsResumed       bool
}

func newRequestTiming() *requestTiming {
	return &requestTiming{started: time.Now()}
}

func (t *requestTiming) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) {
			t.mu.Lock()
			t.dnsStarted = time.Now()
			t.mu.Unlock()
		},
		DNSDone: func(info httptrace.DNSDoneInfo) {
			t.mu.Lock()
			t.dnsDone = time.Now()
			t.dnsErr = info.Err
			t.mu.Unlock()
		},
		ConnectStart: func(_, _ string) {
			t.mu.Lock()
			if t.connectStarted.IsZero() {
				t.connectStarted = time.Now()
			}
			t.mu.Unlock()
		},
		ConnectDone: func(_, _ string, err error) {
			t.mu.Lock()
			t.connectDone = time.Now()

			if err != nil && t.connectErr == nil {
				t.connectErr = err
			}

			t.mu.Unlock()
		},
		TLSHandshakeStart: func() {
			t.mu.Lock()
			t.tlsStarted = time.Now()
			t.mu.Unlock()
		},
		TLSHandshakeDone: func(
			state tls.ConnectionState,
			err error,
		) {
			t.mu.Lock()
			t.tlsDone = time.Now()
			t.tlsErr = err
			t.tlsResumed = state.DidResume
			t.mu.Unlock()
		},
		GotConn: func(info httptrace.GotConnInfo) {
			t.mu.Lock()
			t.gotConn = time.Now()
			t.connectionReused = info.Reused
			t.mu.Unlock()
		},
		GotFirstResponseByte: func() {
			t.mu.Lock()
			t.firstByte = time.Now()
			t.mu.Unlock()
		},
	}
}

func (t *requestTiming) wrapError(host string, err error) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	phase := "request"

	switch {
	case t.gotConn.IsZero() && t.dnsErr != nil:
		phase = "dns_lookup"

	case t.gotConn.IsZero() && t.connectErr != nil:
		phase = "tcp_connect"

	case t.gotConn.IsZero() && t.tlsErr != nil:
		phase = "tls_handshake"

	case !t.tlsStarted.IsZero() && t.tlsDone.IsZero():
		phase = "tls_handshake"

	case !t.connectStarted.IsZero() && t.connectDone.IsZero():
		phase = "tcp_connect"

	case !t.dnsStarted.IsZero() && t.dnsDone.IsZero():
		phase = "dns_lookup"

	case !t.gotConn.IsZero() && t.firstByte.IsZero():
		phase = "response_headers"

	case !t.firstByte.IsZero():
		phase = "response_body"
	}

	return &transportError{
		host:    host,
		phase:   phase,
		elapsed: time.Since(t.started).Round(time.Millisecond),
		reused:  t.connectionReused,
		resumed: t.tlsResumed,
		cause:   err,
	}
}

func requestURI(rawURL string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}

	return req.URL.RequestURI(), nil
}

func drainAndClose(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBodyBytes))
	_ = resp.Body.Close()
}

func waitForContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ValidateTLSConfig uses the startup loader without opening a connection.
func ValidateTLSConfig(cfg config.ShellyTLSConfig) error {
	if !cfg.Configured() {
		return nil
	}
	_, err := loadTLSConfig(cfg)
	return err
}

// Restrict local configuration reads to regular, bounded PEM files. In
// particular, a typo pointing at a device or pipe must not stall a save.
func readTLSFile(path string) ([]byte, error) {
	const maxPEM = 4 << 20
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxPEM {
		return nil, errors.New("expected a regular TLS file of at most 4 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPEM+1))
	if len(data) > maxPEM {
		return nil, errors.New("TLS file exceeds 4 MiB")
	}
	return data, err
}

func loadTLSConfig(cfg config.ShellyTLSConfig) (*tls.Config, error) {
	if strings.TrimSpace(cfg.ServerCAFile) == "" {
		return nil, errors.New("shelly TLS server CA file is required")
	}

	if strings.TrimSpace(cfg.ClientCertFile) == "" {
		return nil, errors.New("shelly TLS client certificate file is required")
	}

	if strings.TrimSpace(cfg.ClientKeyFile) == "" {
		return nil, errors.New("shelly TLS client key file is required")
	}

	caPEM, err := readTLSFile(cfg.ServerCAFile)
	if err != nil {
		return nil, fmt.Errorf(
			"read Shelly server CA %q: %w",
			cfg.ServerCAFile,
			err,
		)
	}

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("shelly server CA file contains no valid certificates")
	}

	certPEM, err := readTLSFile(cfg.ClientCertFile)
	if err != nil {
		return nil, fmt.Errorf("read gateway client certificate: %w", err)
	}
	keyPEM, err := readTLSFile(cfg.ClientKeyFile)
	if err != nil {
		return nil, fmt.Errorf("read gateway client key: %w", err)
	}
	clientCertificate, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("load gateway client certificate and key: %w", err)
	}

	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		RootCAs:            roots,
		Certificates:       []tls.Certificate{clientCertificate},
		ClientSessionCache: tls.NewLRUClientSessionCache(256),
	}, nil
}

func rpcURL(
	tool config.Tool,
	method string,
	query url.Values,
) (string, error) {
	scheme := config.ToolProtocol(tool)
	host := strings.TrimSpace(tool.IP)

	if host == "" {
		return "", errors.New("shelly host is empty")
	}

	if strings.Contains(host, "://") {
		return "", fmt.Errorf(
			"shelly host %q must not include a URL scheme",
			host,
		)
	}

	if strings.TrimSpace(method) == "" {
		return "", errors.New("shelly RPC method is empty")
	}

	u := url.URL{
		Scheme:   scheme,
		Host:     host,
		Path:     "/rpc/" + method,
		RawQuery: query.Encode(),
	}

	return u.String(), nil
}
