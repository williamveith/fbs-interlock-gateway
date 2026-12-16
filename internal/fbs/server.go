package fbs

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync/atomic"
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
	requestID      atomic.Uint64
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

func (s *Server) toolHandler(tool config.Tool) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.handleFBSRequest(w, r, tool)
	})

	return mux
}

func (s *Server) RunToolServer(ctx context.Context, tool config.Tool) error {
	addr := net.JoinHostPort(s.bind, fmt.Sprintf("%d", tool.Port))

	server := &http.Server{
		Addr:              addr,
		Handler:           s.toolHandler(tool),
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       3 * time.Second,
		// Shelly operations are bounded by the Shelly client's configured
		// end-to-end timeout. A fixed three-second WriteTimeout caused Go to
		// abandon valid FBS responses whenever mTLS took longer than three
		// seconds, even when defaults.timeout_ms was intentionally higher.
		WriteTimeout: 0,
		IdleTimeout:  30 * time.Second,
	}

	log.Printf("tool=%q listening on %s switch=%d", logTool(tool), addr, tool.SwitchID)

	if err := httpserver.Run(ctx, server); err != nil {
		return fmt.Errorf("server error for tool=%q port=%d: %w", logTool(tool), tool.Port, err)
	}

	return nil
}

// Keep only a bounded, escaped name and the unique listener port in logs.
func logTool(tool config.Tool) string {
	const limit = 80
	if len(tool.InterlockName) > limit {
		return tool.InterlockName[:limit]
	}
	return tool.InterlockName
}

func logMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPost, http.MethodDelete,
		http.MethodPatch, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return method
	default:
		return "OTHER"
	}
}

func logRemote(remote string) string {
	// RemoteAddr is the socket peer. Never trust forwarding headers.
	if len(remote) <= 64 {
		if peer, err := netip.ParseAddrPort(remote); err == nil && peer.Addr().Zone() == "" {
			return remote
		}
	}
	return "unknown"
}

func operation(path string) string {
	switch path {
	case "/status":
		return "status"
	case "/on":
		return "on"
	case "/off":
		return "off"
	default:
		return "unknown"
	}
}

func (s *Server) handleFBSRequest(w http.ResponseWriter, r *http.Request, tool config.Tool) {
	start := time.Now()
	id := s.requestID.Add(1)
	op := operation(r.URL.Path)
	method := logMethod(r.Method)
	remote := logRemote(r.RemoteAddr)
	log.Printf("FBS_IN id=%d tool=%q port=%d op=%s method=%s remote=%s", id, logTool(tool), tool.Port, op, method, remote)

	status := http.StatusOK
	outcome, failure := "rejected", "none"
	var writeErr error
	var output bool
	defer func() {
		if recover() != nil {
			// A panic value can contain arbitrary data, including request contents.
			status = http.StatusOK
			outcome, failure = "fallback", "panic"
			output = s.safeOutput
			writeErr = writeFBS(w, output)
		}
		reported := "none"
		if status == http.StatusOK {
			reported = "off"
			if output {
				reported = "on"
			}
		}
		log.Printf("FBS_OUT id=%d port=%d op=%s status=%d duration=%s outcome=%s reported=%s failure=%s write_failed=%t",
			id, tool.Port, op, status, time.Since(start), outcome, reported, failure, writeErr != nil)
	}()

	switch {
	case r.Method != http.MethodGet:
		status, failure = http.StatusMethodNotAllowed, "rejected_method"
		http.Error(w, "method not allowed", status)
		return
	case r.URL.RawQuery != "":
		status, failure = http.StatusBadRequest, "rejected_query"
		http.Error(w, "bad request", status)
		return
	case op == "unknown":
		status, failure = http.StatusNotFound, "rejected_path"
		http.NotFound(w, r)
		return
	}

	var revision uint64
	var err error
	if op == "status" {
		var result shelly.SwitchStatus
		result, revision, err = s.shelly.GetStatusOrdered(r.Context(), tool, s.statusRecorder)
		output = result.Output
		outcome = "observed"
	} else {
		output = op == "on"
		revision, err = s.shelly.SetOrdered(r.Context(), tool, output, s.statusRecorder)
		outcome = "acknowledged"
	}
	if err != nil {
		output = s.safeOutput
		outcome, failure = "fallback", shelly.FailureFields(err)
	}
	// Unscheduled requests have no device evidence to publish.
	if recorder := s.statusRecorder; recorder != nil && revision != 0 {
		switch {
		case err != nil:
			recorder.RecordFailure(tool, output, err, revision)
		case op == "status":
			recorder.RecordSuccess(tool, output, revision)
		default:
			recorder.RecordAcknowledgment(tool, output, revision)
		}
	}
	writeErr = writeFBS(w, output)
}

func writeFBS(w http.ResponseWriter, state bool) error {
	body := fbsOff
	if state {
		body = fbsOn
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)

	_, err := w.Write(body)
	return err
}
