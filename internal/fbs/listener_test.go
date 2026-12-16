package fbs

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestRunToolServerReportsOccupiedPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	tool := testTool()
	tool.Port = listener.Addr().(*net.TCPAddr).Port
	server, _ := newTestServer(false, &fakeShellyClient{})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err = server.RunToolServer(ctx, tool)
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "listen" || !strings.Contains(err.Error(), tool.InterlockName) || ctx.Err() != nil {
		t.Fatalf("expected an immediate bind error identifying the tool: %v", err)
	}
}
