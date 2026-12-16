package fbs

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/httpserver"
	"github.com/williamveith/fbs-interlock-gateway/internal/shelly"
)

type ShellyClient interface {
	GetStatusOrdered(ctx context.Context, tool config.Tool, source shelly.RevisionSource) (shelly.SwitchStatus, uint64, error)
	SetOrdered(ctx context.Context, tool config.Tool, on bool, source shelly.RevisionSource) (uint64, error)
}

type StatusRecorder interface {
	shelly.RevisionSource
	RecordSuccess(tool config.Tool, output bool, revision uint64)
	RecordAcknowledgment(tool config.Tool, output bool, revision uint64)
	RecordFailure(tool config.Tool, safeOutput bool, err error, revision uint64)
}

type Server struct {
	bind           string
	safeOutput     bool
	shelly         ShellyClient
	statusRecorder StatusRecorder
}

type responseRecorder struct {
	http.ResponseWriter
	status int
	body   strings.Builder
}

var (
	fbsOn  = []byte(`{"Success":1,"State":1}`)
	fbsOff = []byte(`{"Success":1,"State":0}`)
)

func NewServer(
	bind string,
	safeOutput bool,
	shellyClient ShellyClient,
	statusRecorder StatusRecorder,
) *Server {
	return &Server{
		bind:           bind,
		safeOutput:     safeOutput,
		shelly:         shellyClient,
		statusRecorder: statusRecorder,
	}
}

func (s *Server) RunToolServer(ctx context.Context, tool config.Tool) error {
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.handleFBSRequest(w, r, tool)
	})

	addr := net.JoinHostPort(s.bind, fmt.Sprintf("%d", tool.Port))

	server := &http.Server{
		Addr:              addr,
		Handler:           recoverMiddleware(loggingMiddleware(mux), s.safeOutput),
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       3 * time.Second,
		// Shelly operations are bounded by the Shelly client's configured
		// end-to-end timeout. A fixed three-second WriteTimeout caused Go to
		// abandon valid FBS responses whenever mTLS took longer than three
		// seconds, even when defaults.timeout_ms was intentionally higher.
		WriteTimeout: 0,
		IdleTimeout:  30 * time.Second,
	}

	log.Printf("tool=%s listening on %s -> shelly=%s switch=%d", tool.InterlockName, addr, tool.IP, tool.SwitchID)

	if err := httpserver.Run(ctx, server); err != nil {
		return fmt.Errorf("server error for tool=%s port=%d: %w", tool.InterlockName, tool.Port, err)
	}

	return nil
}

func (s *Server) handleFBSRequest(w http.ResponseWriter, r *http.Request, tool config.Tool) {
	logFBSRequest(tool, r)

	if r.Method != http.MethodGet {
		log.Printf(
			"tool=%q rejected_method method=%q path=%q",
			tool.InterlockName,
			r.Method,
			r.URL.Path,
		)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if r.URL.RawQuery != "" {
		log.Printf(
			"tool=%q rejected_query path=%q query=%q",
			tool.InterlockName,
			r.URL.Path,
			r.URL.RawQuery,
		)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	switch r.URL.Path {
	case "/status":
		s.handleStatus(w, r, tool)

	case "/on":
		s.handleSet(w, r, tool, true)

	case "/off":
		s.handleSet(w, r, tool, false)

	default:
		log.Printf(
			"tool=%q rejected_path path=%q",
			tool.InterlockName,
			r.URL.Path,
		)
		http.NotFound(w, r)
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request, tool config.Tool) {
	status, revision, err := s.shelly.GetStatusOrdered(r.Context(), tool, s.statusRecorder)
	if err != nil {
		log.Printf("tool=%s shelly_status_error=%v", tool.InterlockName, err)
		s.recordFailure(tool, err, revision)
		writeFBS(w, s.safeOutput)
		return
	}

	if recorder := s.statusRecorder; recorder != nil && revision != 0 {
		recorder.RecordSuccess(tool, status.Output, revision)
	}
	writeFBS(w, status.Output)
}

func (s *Server) handleSet(w http.ResponseWriter, r *http.Request, tool config.Tool, on bool) {
	revision, err := s.shelly.SetOrdered(r.Context(), tool, on, s.statusRecorder)
	if err != nil {
		log.Printf("tool=%s shelly_set_error command=%s error=%v", tool.InterlockName, onOff(on), err)
		s.recordFailure(tool, err, revision)
		writeFBS(w, s.safeOutput)
		return
	}

	if recorder := s.statusRecorder; recorder != nil && revision != 0 {
		recorder.RecordAcknowledgment(tool, on, revision)
	}
	writeFBS(w, on)
}

func (s *Server) recordFailure(tool config.Tool, err error, revision uint64) {
	// A request that never got a device slot has no device evidence to publish.
	if s.statusRecorder == nil || revision == 0 {
		return
	}

	s.statusRecorder.RecordFailure(
		tool,
		s.safeOutput,
		err,
		revision,
	)
}

func writeFBS(w http.ResponseWriter, state bool) {
	body := fbsOff
	if state {
		body = fbsOn
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)

	if _, err := w.Write(body); err != nil {
		log.Printf("failed to write FBS response: %v", err)
	}
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func (rr *responseRecorder) WriteHeader(code int) {
	rr.status = code
	rr.ResponseWriter.WriteHeader(code)
}

func (rr *responseRecorder) Write(data []byte) (int, error) {
	rr.body.Write(data)
	return rr.ResponseWriter.Write(data)
}

func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		rr := &responseRecorder{
			ResponseWriter: w,
			status:         http.StatusOK,
		}

		next.ServeHTTP(rr, r)

		responseBody := rr.body.String()
		if len(responseBody) > 2048 {
			responseBody = responseBody[:2048] + "...[truncated]"
		}

		log.Printf(
			"FBS_OUT method=%q url=%q remote=%q status=%d duration=%q body=%q",
			r.Method,
			r.URL.String(),
			r.RemoteAddr,
			rr.status,
			time.Since(start),
			responseBody,
		)
	})
}

func logFBSRequest(tool config.Tool, r *http.Request) {
	body := ""

	if r.Body != nil && r.ContentLength != 0 {
		data, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		if err == nil {
			body = string(data)
		}

		r.Body = io.NopCloser(strings.NewReader(body))
	}

	log.Printf(
		"FBS_IN tool=%q method=%q url=%q proto=%q host=%q remote=%q user_agent=%q content_type=%q accept=%q auth_present=%t body=%q",
		tool.InterlockName,
		r.Method,
		r.URL.String(),
		r.Proto,
		r.Host,
		r.RemoteAddr,
		r.UserAgent(),
		r.Header.Get("Content-Type"),
		r.Header.Get("Accept"),
		r.Header.Get("Authorization") != "",
		body,
	)
}

func recoverMiddleware(next http.Handler, safeOutput bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("panic recovered: %v", recovered)
				writeFBS(w, safeOutput)
			}
		}()

		next.ServeHTTP(w, r)
	})
}
