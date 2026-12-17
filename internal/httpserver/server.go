// Package httpserver coordinates the lifetime of the gateway's HTTP listeners.
package httpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

const (
	shutdownTimeout    = 3 * time.Second
	forcedDrainTimeout = time.Second
)

// Bound owns a reserved listener. Close on startup failure or call Serve
// once to transfer ownership to the HTTP server.
type Bound struct {
	server     *http.Server
	listener   net.Listener
	AfterServe func() error
}

func Bind(ctx context.Context, server *http.Server) (*Bound, error) {
	var lc net.ListenConfig
	listener, err := lc.Listen(ctx, "tcp", server.Addr)
	if err != nil {
		return nil, err
	}
	return &Bound{server: server, listener: listener}, nil
}

func (b *Bound) Close() error { return b.listener.Close() }

func (b *Bound) Serve(ctx context.Context) error {
	err := serve(ctx, b.server, b.listener, shutdownTimeout, forcedDrainTimeout)
	if b.AfterServe != nil {
		err = errors.Join(err, b.AfterServe())
	}
	if err != nil {
		return fmt.Errorf("HTTP %s: %w", b.server.Addr, err)
	}
	return nil
}

func serve(ctx context.Context, server *http.Server, listener net.Listener, grace, forcedDrain time.Duration) error {
	// Cancellation stops admission first. Requests keep their own deadlines
	// until the grace period expires, even if the parent is already canceled.
	requests, cancelRequests := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelRequests()
	server.BaseContext = func(net.Listener) context.Context { return requests }

	// Close tears down sockets but can return before handlers finish. Count
	// connections, not requests, so keep-alive traffic needs no extra locking.
	// Serve holds one reference until no more StateNew callbacks are possible.
	var live atomic.Int64
	live.Store(1)
	drained := make(chan struct{})
	release := func() {
		if live.Add(-1) == 0 {
			close(drained)
		}
	}
	server.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			live.Add(1)
		case http.StateClosed, http.StateHijacked:
			release()
		}
	}

	served := make(chan struct{})
	var serveErr error
	go func() {
		serveErr = server.Serve(listener)
		release()
		close(served)
	}()

	select {
	case <-ctx.Done():
	case <-served:
		// A listener failure can also leave accepted requests in flight.
	}

	// Serve returns as soon as the listener closes. The owner must wait for
	// Shutdown itself before the gateway can release the database and logs.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	shutdownErr := server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		log.Printf("HTTP %s graceful shutdown failed: %v; forcing close", server.Addr, shutdownErr)
		cancelRequests()
		if err := server.Close(); err != nil {
			log.Printf("HTTP %s forced close failed: %v", server.Addr, err)
			shutdownErr = errors.Join(shutdownErr, fmt.Errorf("forced close: %w", err))
		}
		select {
		case <-drained:
		case <-time.After(forcedDrain):
			log.Printf("HTTP %s handlers still running %s after forced close", server.Addr, forcedDrain)
			shutdownErr = errors.Join(shutdownErr, errors.New("handlers did not exit after forced close"))
		}
	}
	<-served
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, shutdownErr)
}
