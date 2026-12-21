package admin

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/httpserver"
	"github.com/williamveith/fbs-interlock-gateway/internal/shelly"
	"github.com/williamveith/fbs-interlock-gateway/internal/status"
)

const (
	maxConfigRequestBytes = 1 << 20 // 1 MiB
	maxHeaderBytes        = 32 << 10

	maxConcurrentStatusRequests   = 32
	statusRefreshTimeout          = 2 * time.Minute
	statusRefreshInProgressHeader = "X-Status-Refresh-In-Progress"

	readHeaderTimeout = 2 * time.Second
	readTimeout       = 10 * time.Second
	writeTimeout      = 10 * time.Second
	idleTimeout       = 30 * time.Second
	restartDelay      = 500 * time.Millisecond
	logExportTimeout  = 5 * time.Minute
)

const configRevisionHeader = "X-Config-Revision"

var ErrConfigConflict = errors.New("configuration changed since it was loaded. Reload the page and review your changes before saving again")

type ConfigStore interface {
	EditorSnapshot() (config.Config, string)
	EditConfig(ctx context.Context, expected string, edit func(config.Config) config.Config) (string, error)
	ActiveConfigSnapshot() config.Config
	RestartRequired() bool
}

type StatusClient interface {
	GetStatusAdminOrdered(
		ctx context.Context,
		tool config.Tool,
		source shelly.RevisionSource,
	) (shelly.SwitchStatus, uint64, error)
}

type CertificateClient interface {
	GetServerCertificate(host string) (shelly.ServerCertificateInfo, bool)
}

// Only affects the Admin display. Age never triggers device traffic.
const staleOutputAfter = time.Minute

const certificateRenewalWarning = 90 * 24 * time.Hour

type CertificateStatus struct {
	State         string     `json:"state"`
	Subject       string     `json:"subject,omitempty"`
	Issuer        string     `json:"issuer,omitempty"`
	SerialNumber  string     `json:"serial_number,omitempty"`
	NotBefore     *time.Time `json:"not_before,omitempty"`
	NotAfter      *time.Time `json:"not_after,omitempty"`
	ObservedAt    *time.Time `json:"observed_at,omitempty"`
	DaysRemaining *int       `json:"days_remaining,omitempty"`
}

type toolStatusWithCertificate struct {
	status.ToolStatus
	OutputStale bool              `json:"output_stale"`
	Certificate CertificateStatus `json:"certificate"`
}

func outputStale(row status.ToolStatus, now time.Time) bool {
	return row.Enabled && row.Connected && !row.UpdatedAt.IsZero() &&
		now.Sub(row.UpdatedAt) >= staleOutputAfter
}

func certificateState(tool status.ToolStatus, client CertificateClient, now time.Time) CertificateStatus {
	if config.ToolProtocol(config.Tool{Protocol: tool.Protocol}) != "https" {
		return CertificateStatus{State: "not_applicable"}
	}
	if client == nil {
		return CertificateStatus{State: "unknown"}
	}
	info, exists := client.GetServerCertificate(strings.TrimSpace(tool.IP))
	if !exists {
		return CertificateStatus{State: "unknown"}
	}

	remaining := info.NotAfter.Sub(now)
	daysRemaining := int(remaining / (24 * time.Hour))
	if remaining%(24*time.Hour) > 0 {
		daysRemaining++
	}
	state := "valid"
	switch {
	case now.Before(info.NotBefore):
		state = "not_yet_valid"
	case !now.Before(info.NotAfter):
		state = "expired"
	case remaining <= certificateRenewalWarning:
		state = "expiring_soon"
	}
	return CertificateStatus{
		State:         state,
		Subject:       info.Subject,
		Issuer:        info.Issuer,
		SerialNumber:  info.SerialNumber,
		NotBefore:     &info.NotBefore,
		NotAfter:      &info.NotAfter,
		ObservedAt:    &info.ObservedAt,
		DaysRemaining: &daysRemaining,
	}
}

type LogExporter interface {
	Export(ctx context.Context, dst io.Writer) error
	ExportFilename(now time.Time) string
}

type Server struct {
	addr             string
	store            ConfigStore
	statusClient     StatusClient
	statusStore      *status.Store
	restartRequested chan<- struct{}
	logExporter      LogExporter

	statusMu      sync.Mutex
	refreshDone   chan struct{}
	cancelRefresh context.CancelFunc
	stopping      bool
}

type ToolStatus = status.ToolStatus

type adminConfigRequest struct {
	Bind     string             `json:"bind"`
	Defaults config.Defaults    `json:"defaults"`
	Tools    []adminToolRequest `json:"tools"`
}

// Use a non-pointer field so JSON null and duplicate keys cannot reset a
// previously supplied ID. Zero is a real channel, never a default for a PUT.
type switchIDInput struct {
	value int
	set   bool
}

func (id *switchIDInput) UnmarshalJSON(data []byte) error {
	n, err := strconv.Atoi(string(data))
	if id.set || err != nil || n < 0 || int64(n) > config.MaxSwitchID {
		return errors.New("switch_id must be supplied once as a nonnegative, browser-safe integer")
	}
	id.value, id.set = n, true
	return nil
}

type adminToolRequest struct {
	InterlockName string        `json:"interlock_name"`
	IP            string        `json:"ip"`
	Protocol      string        `json:"protocol"`
	Port          int           `json:"port"`
	SwitchID      switchIDInput `json:"switch_id"`
	Username      *string       `json:"username"`
	Password      *string       `json:"password"`

	// PasswordSet is accepted because the frontend receives it from GET
	// and may send it back with the configuration. It is informational only.
	PasswordSet bool `json:"password_set,omitempty"`

	// ClearPassword must be true to intentionally remove a stored password.
	ClearPassword bool `json:"clear_password,omitempty"`

	Enabled bool `json:"enabled"`
}

type adminConfigResponse struct {
	Bind     string                `json:"bind"`
	Defaults adminDefaultsResponse `json:"defaults"`
	Tools    []adminToolResponse   `json:"tools"`
}

type adminDefaultsResponse struct {
	TimeoutMS        int                    `json:"timeout_ms"`
	SafeStateOnError string                 `json:"safe_state_on_error"`
	ShellyTLS        config.ShellyTLSConfig `json:"shelly_tls"`
}

type adminToolResponse struct {
	InterlockName string  `json:"interlock_name"`
	IP            string  `json:"ip"`
	Protocol      string  `json:"protocol"`
	Port          int     `json:"port"`
	SwitchID      int     `json:"switch_id"`
	Username      *string `json:"username"`
	PasswordSet   bool    `json:"password_set"`
	Enabled       bool    `json:"enabled"`
}

//go:embed web
var embeddedWeb embed.FS

func New(
	addr string,
	store ConfigStore,
	statusClient StatusClient,
	statusStore *status.Store,
	restartRequested chan<- struct{},
) *Server {
	return &Server{
		addr:             addr,
		store:            store,
		statusClient:     statusClient,
		statusStore:      statusStore,
		restartRequested: restartRequested,
	}
}

func (s *Server) SetLogExporter(exporter LogExporter) {
	s.logExporter = exporter
}

// Bind is called after every device listener has been reserved.
func (s *Server) Bind(ctx context.Context, version string) (*httpserver.Bound, error) {
	if !isLoopbackAdminAddress(s.addr) {
		return nil, fmt.Errorf(
			"admin UI must listen on a loopback address, got %q",
			s.addr,
		)
	}

	webRoot, err := fs.Sub(embeddedWeb, "web")
	if err != nil {
		return nil, fmt.Errorf(
			"failed to load embedded web files: %w",
			err,
		)
	}

	mux := http.NewServeMux()

	mux.HandleFunc("/api/ready", readinessHandler(ctx, version))
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/logs/export", s.handleLogExport)
	mux.HandleFunc("/api/restart", s.handleRestart)
	mux.Handle("/", http.FileServer(http.FS(webRoot)))

	var handler http.Handler = mux

	handler = s.crossSiteProtectionMiddleware(handler)
	handler = hostValidationMiddleware(handler)
	handler = s.securityHeadersMiddleware(handler)

	server := &http.Server{
		Addr:              s.addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}

	bound, err := httpserver.Bind(ctx, server)
	if err != nil {
		return nil, err
	}
	bound.AfterServe = s.stopRefresh
	return bound, nil
}

func readinessHandler(ctx context.Context, version string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		setAPINoStoreHeaders(w)
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// HTTP handlers otherwise keep their own contexts while draining.
		if ctx.Err() != nil {
			http.Error(w, "gateway stopping", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Ready   bool   `json:"ready"`
			Version string `json:"version"`
		}{true, version})
	}
}

func (s *Server) handleConfig(
	w http.ResponseWriter,
	r *http.Request,
) {
	setAPINoStoreHeaders(w)

	switch r.Method {
	case http.MethodGet:
		s.handleGetConfig(w)

	case http.MethodPut:
		s.handlePutConfig(w, r)

	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(
			w,
			"method not allowed",
			http.StatusMethodNotAllowed,
		)
	}
}

func (s *Server) handleGetConfig(w http.ResponseWriter) {
	cfg, revision := s.store.EditorSnapshot()
	w.Header().Set(configRevisionHeader, revision)

	response := adminConfigResponse{
		Bind: cfg.Bind,
		Defaults: adminDefaultsResponse{
			TimeoutMS:        cfg.Defaults.TimeoutMS,
			SafeStateOnError: cfg.Defaults.SafeStateOnError,
			ShellyTLS:        cfg.Defaults.ShellyTLS,
		},
		Tools: make([]adminToolResponse, len(cfg.Tools)),
	}

	for i, tool := range cfg.Tools {
		response.Tools[i] = adminToolResponse{
			InterlockName: tool.InterlockName,
			IP:            tool.IP,
			Protocol:      config.ToolProtocol(tool),
			Port:          tool.Port,
			SwitchID:      tool.SwitchID,
			Username:      cloneStringPointer(tool.Username),
			PasswordSet:   hasNonEmptyString(tool.Password),
			Enabled:       tool.Enabled,
		}
	}

	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handlePutConfig(
	w http.ResponseWriter,
	r *http.Request,
) {
	var request adminConfigRequest

	if err := decodeSingleJSON(
		w,
		r,
		maxConfigRequestBytes,
		&request,
	); err != nil {
		http.Error(
			w,
			"invalid JSON: "+err.Error(),
			http.StatusBadRequest,
		)
		return
	}

	if request.Tools == nil {
		http.Error(w, "invalid config: tools must be an array (use [] for none)", http.StatusBadRequest)
		return
	}

	for _, tool := range request.Tools {
		if !tool.SwitchID.set {
			http.Error(w, "invalid config: every tool requires an explicit switch_id", http.StatusBadRequest)
			return
		}
	}

	// Older clients may omit the header. Never treat an empty or duplicate
	// precondition as an unconditional save.
	var expected string
	if values := r.Header.Values(configRevisionHeader); len(values) > 0 {
		if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
			http.Error(w, "invalid configuration revision", http.StatusBadRequest)
			return
		}
		expected = values[0]
	}

	revision, err := s.store.EditConfig(r.Context(), expected, func(current config.Config) config.Config {
		return buildUpdatedConfig(current, request)
	})
	if errors.Is(err, ErrConfigConflict) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(
			w,
			err.Error(),
			http.StatusBadRequest,
		)
		return
	}

	w.Header().Set(configRevisionHeader, revision)
	writeJSON(w, http.StatusOK, map[string]bool{
		"saved":            true,
		"restart_required": true,
	})
}

func buildUpdatedConfig(
	current config.Config,
	request adminConfigRequest,
) config.Config {
	matched := matchExistingTools(current.Tools, request.Tools)
	tools := make([]config.Tool, len(request.Tools))

	for i, incoming := range request.Tools {
		password := requestedPassword(incoming, matched[i])

		tools[i] = config.Tool{
			InterlockName: strings.TrimSpace(
				incoming.InterlockName,
			),
			IP: strings.TrimSpace(incoming.IP),
			Protocol: config.ToolProtocol(config.Tool{
				Protocol: incoming.Protocol,
			}),
			Port:     incoming.Port,
			SwitchID: incoming.SwitchID.value,
			Username: normalizeOptionalString(
				incoming.Username,
			),
			Password: password,
			Enabled:  incoming.Enabled,
		}
	}

	return config.Config{
		Bind:     strings.TrimSpace(request.Bind),
		Defaults: request.Defaults,
		Tools:    tools,
	}
}

// matchExistingTools reserves retained names across the entire request before
// matching ports. Each previous identity can be used at most once, even if
// its password will be explicitly replaced or cleared.
func matchExistingTools(
	current []config.Tool,
	incoming []adminToolRequest,
) []*config.Tool {
	byPort := make(map[int]*config.Tool, len(current))
	byName := make(map[string]*config.Tool, len(current))
	nameCount := make(map[string]int, len(current))

	for i := range current {
		tool := &current[i]
		byPort[tool.Port] = tool
		name := normalizeToolName(tool.InterlockName)
		if name != "" {
			byName[name] = tool
			nameCount[name]++
		}
	}

	matched := make([]*config.Tool, len(incoming))
	used := make(map[*config.Tool]bool, len(current))

	for i, tool := range incoming {
		name := normalizeToolName(tool.InterlockName)
		if nameCount[name] != 1 {
			continue
		}
		if previous, ok := byName[name]; ok && !used[previous] {
			matched[i] = previous
			used[previous] = true
		}
	}

	// Preserve passwords for renames only when the previous port's identity
	// has not already been assigned to another incoming interlock.
	for i, tool := range incoming {
		if matched[i] != nil {
			continue
		}
		if previous, ok := byPort[tool.Port]; ok && !used[previous] {
			matched[i] = previous
			used[previous] = true
		}
	}

	return matched
}

func requestedPassword(
	incoming adminToolRequest,
	previous *config.Tool,
) *string {
	if incoming.ClearPassword {
		return nil
	}

	if hasNonEmptyString(incoming.Password) {
		return cloneTrimmedStringPointer(incoming.Password)
	}

	if previous != nil {
		return cloneStringPointer(previous.Password)
	}

	return nil
}

func normalizeToolName(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func normalizeOptionalString(value *string) *string {
	if value == nil {
		return nil
	}

	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}

	return &trimmed
}

func cloneTrimmedStringPointer(value *string) *string {
	if value == nil {
		return nil
	}

	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}

	return &trimmed
}

func hasNonEmptyString(value *string) bool {
	return value != nil &&
		strings.TrimSpace(*value) != ""
}

func cloneStringPointer(value *string) *string {
	if value == nil {
		return nil
	}

	copied := *value
	return &copied
}

func (s *Server) handleStatus(
	w http.ResponseWriter,
	r *http.Request,
) {
	setAPINoStoreHeaders(w)

	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(
			w,
			"method not allowed",
			http.StatusMethodNotAllowed,
		)
		return
	}

	w.Header().Set("X-Restart-Required", strconv.FormatBool(s.store.RestartRequired()))
	refreshRequested := r.URL.Query().Get("refresh") == "1"

	results, refreshInProgress := s.statusSnapshot(
		refreshRequested,
	)

	if refreshInProgress {
		w.Header().Set(
			statusRefreshInProgressHeader,
			"true",
		)
	} else {
		w.Header().Set(
			statusRefreshInProgressHeader,
			"false",
		)
	}

	var certificateClient CertificateClient
	if provider, ok := s.statusClient.(CertificateClient); ok {
		certificateClient = provider
	}
	now := time.Now().UTC()
	response := make([]toolStatusWithCertificate, len(results))
	for i, row := range results {
		response[i] = toolStatusWithCertificate{
			ToolStatus:  row,
			OutputStale: outputStale(row, now),
			Certificate: certificateState(row, certificateClient, now),
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) statusSnapshot(
	refreshRequested bool,
) ([]ToolStatus, bool) {
	s.statusMu.Lock()

	if refreshRequested && s.refreshDone == nil && !s.stopping {
		// A fleet refresh outlives the request that started it. Its lifetime
		// belongs to this server, not to the browser connection.
		ctx, cancel := context.WithTimeout(context.Background(), statusRefreshTimeout)
		s.refreshDone = make(chan struct{})
		s.cancelRefresh = cancel
		go s.refreshStatuses(ctx)
	}
	refreshInProgress := s.refreshDone != nil
	s.statusMu.Unlock()

	return s.statusStore.Snapshot(), refreshInProgress
}

func (s *Server) refreshStatuses(ctx context.Context) {
	defer func() {
		s.statusMu.Lock()
		s.cancelRefresh()
		s.cancelRefresh = nil
		close(s.refreshDone)
		s.refreshDone = nil
		s.statusMu.Unlock()
	}()

	if err := s.collectStatuses(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("admin status refresh failed: %v", err)
	}
}

func (s *Server) stopRefresh() error {
	s.statusMu.Lock()
	s.stopping = true
	cancel, done := s.cancelRefresh, s.refreshDone
	s.statusMu.Unlock()
	if done == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-time.After(time.Second):
		return errors.New("admin status refresh did not exit after cancellation")
	}
}

func (s *Server) collectStatuses(ctx context.Context) error {
	cfg := s.store.ActiveConfigSnapshot()
	safeOutput := config.SafeOutput(cfg)
	enabledCount := 0

	for _, tool := range cfg.Tools {
		if tool.Enabled {
			enabledCount++
		}
	}

	if enabledCount == 0 {
		return nil
	}

	workerCount := min(
		enabledCount,
		maxConcurrentStatusRequests,
	)

	jobs := make(chan config.Tool)

	var workers sync.WaitGroup
	workers.Add(workerCount)

	for range workerCount {
		go func() {
			defer workers.Done()

			for tool := range jobs {
				if ctx.Err() != nil {
					return
				}

				switchStatus, revision, err :=
					s.statusClient.GetStatusAdminOrdered(ctx, tool, s.statusStore)

				// Server shutdown is not evidence of a device failure.
				if errors.Is(ctx.Err(), context.Canceled) {
					return
				}
				if revision == 0 || errors.Is(err, shelly.ErrAdminStatusDeferred) {
					continue
				}

				if err != nil {
					s.statusStore.RecordFailure(
						tool,
						safeOutput,
						err,
						revision,
					)
					continue
				}

				s.statusStore.RecordSuccess(
					tool,
					switchStatus.Output,
					revision,
				)
			}
		}()
	}

sendJobs:
	for _, tool := range cfg.Tools {
		if !tool.Enabled {
			continue
		}

		select {
		case jobs <- tool:
		case <-ctx.Done():
			break sendJobs
		}
	}

	close(jobs)
	workers.Wait()

	return ctx.Err()
}

func (s *Server) handleLogExport(
	w http.ResponseWriter,
	r *http.Request,
) {
	setAPINoStoreHeaders(w)

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(
			w,
			"method not allowed",
			http.StatusMethodNotAllowed,
		)
		return
	}

	if s.logExporter == nil {
		http.Error(
			w,
			"application log export is unavailable",
			http.StatusServiceUnavailable,
		)
		return
	}

	ctx, cancel := context.WithTimeout(
		r.Context(),
		logExportTimeout,
	)
	defer cancel()

	filename := strings.TrimSpace(
		s.logExporter.ExportFilename(time.Now()),
	)
	if filename == "" {
		filename = "logs.log"
	}

	disposition := mime.FormatMediaType(
		"attachment",
		map[string]string{"filename": filename},
	)

	w.Header().Set(
		"Content-Type",
		"text/plain; charset=utf-8",
	)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	controller := http.NewResponseController(w)
	deadline := time.Now().Add(logExportTimeout)
	if err := controller.SetWriteDeadline(deadline); err != nil &&
		!errors.Is(err, http.ErrNotSupported) {
		log.Printf(
			"admin log export could not extend write deadline: %v",
			err,
		)
	}

	log.Printf("admin log export started")

	if err := s.logExporter.Export(ctx, w); err != nil {
		log.Printf("admin log export failed: %v", err)
		return
	}

	log.Printf("admin log export completed")
}

func (s *Server) handleRestart(
	w http.ResponseWriter,
	r *http.Request,
) {
	setAPINoStoreHeaders(w)

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(
			w,
			"method not allowed",
			http.StatusMethodNotAllowed,
		)
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{
		"restart_requested": true,
	})

	go func() {
		timer := time.NewTimer(restartDelay)
		defer timer.Stop()

		<-timer.C

		select {
		case s.restartRequested <- struct{}{}:
		default:
		}
	}()
}

func decodeSingleJSON(
	w http.ResponseWriter,
	r *http.Request,
	maxBytes int64,
	destination any,
) error {
	r.Body = http.MaxBytesReader(
		w,
		r.Body,
		maxBytes,
	)
	defer r.Body.Close()

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(destination); err != nil {
		return err
	}

	var trailing any

	err := decoder.Decode(&trailing)

	switch {
	case errors.Is(err, io.EOF):
		return nil

	case err == nil:
		return errors.New(
			"request body must contain exactly one JSON value",
		)

	default:
		return fmt.Errorf(
			"invalid trailing data: %w",
			err,
		)
	}
}

func writeJSON(
	w http.ResponseWriter,
	status int,
	value any,
) {
	var buffer bytes.Buffer

	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(true)

	if err := encoder.Encode(value); err != nil {
		log.Printf(
			"failed to encode JSON response: %v",
			err,
		)

		http.Error(
			w,
			"failed to encode response",
			http.StatusInternalServerError,
		)
		return
	}

	w.Header().Set(
		"Content-Type",
		"application/json; charset=utf-8",
	)
	w.WriteHeader(status)

	if _, err := w.Write(buffer.Bytes()); err != nil {
		log.Printf(
			"failed to write JSON response: %v",
			err,
		)
	}
}

func setAPINoStoreHeaders(w http.ResponseWriter) {
	w.Header().Set(
		"Cache-Control",
		"no-store, max-age=0",
	)
	w.Header().Set("Pragma", "no-cache")
}

func hostValidationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			host := normalizeAdminHost(r.Host)

			switch host {
			case "127.0.0.1:18090",
				"localhost:18090":
				next.ServeHTTP(w, r)

			default:
				http.Error(
					w,
					"invalid host",
					http.StatusForbidden,
				)
			}
		},
	)
}

func (s *Server) crossSiteProtectionMiddleware(
	next http.Handler,
) http.Handler {
	return http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if isSafeMethod(r.Method) {
				next.ServeHTTP(w, r)
				return
			}

			if strings.EqualFold(
				r.Header.Get("Sec-Fetch-Site"),
				"cross-site",
			) {
				http.Error(
					w,
					"cross-site request rejected",
					http.StatusForbidden,
				)
				return
			}

			origin := strings.TrimSpace(
				r.Header.Get("Origin"),
			)

			if origin != "" &&
				!originMatchesRequest(origin, r) {
				http.Error(
					w,
					"request origin rejected",
					http.StatusForbidden,
				)
				return
			}

			next.ServeHTTP(w, r)
		},
	)
}

func isSafeMethod(method string) bool {
	switch method {
	case http.MethodGet,
		http.MethodHead,
		http.MethodOptions:
		return true

	default:
		return false
	}
}

func originMatchesRequest(
	origin string,
	r *http.Request,
) bool {
	parsedOrigin, err := url.Parse(origin)
	if err != nil {
		return false
	}

	if parsedOrigin.Scheme != "http" &&
		parsedOrigin.Scheme != "https" {
		return false
	}

	if parsedOrigin.Opaque != "" || parsedOrigin.User != nil ||
		parsedOrigin.Path != "" || parsedOrigin.RawPath != "" ||
		parsedOrigin.RawQuery != "" || parsedOrigin.ForceQuery ||
		parsedOrigin.Fragment != "" || parsedOrigin.RawFragment != "" ||
		strings.ContainsAny(origin, "?#") {
		return false
	}

	return strings.ToLower(parsedOrigin.Host) ==
		normalizeAdminHost(r.Host)
}

func (s *Server) securityHeadersMiddleware(
	next http.Handler,
) http.Handler {
	return http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(
				"X-Content-Type-Options",
				"nosniff",
			)
			w.Header().Set(
				"X-Frame-Options",
				"DENY",
			)
			w.Header().Set(
				"Referrer-Policy",
				"same-origin",
			)
			w.Header().Set(
				"Permissions-Policy",
				"camera=(), microphone=(), geolocation=()",
			)
			w.Header().Set(
				"Content-Security-Policy",
				"default-src 'self'; "+
					"base-uri 'none'; "+
					"object-src 'none'; "+
					"frame-ancestors 'none'; "+
					"form-action 'self'; "+
					"img-src 'self' data:; "+
					"style-src 'self' 'unsafe-inline'; "+
					"script-src 'self' 'unsafe-inline'",
			)

			next.ServeHTTP(w, r)
		},
	)
}

func isLoopbackAdminAddress(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}

	if strings.EqualFold(host, "localhost") {
		return true
	}

	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func normalizeAdminHost(host string) string {
	return strings.ToLower(strings.Trim(host, " \t"))
}
