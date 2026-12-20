package httpserver

import (
	"errors"
	"net"
	"net/http"
	"testing"
)

func TestClosedListenerPropagatesFailure(t *testing.T) {
	b, err := Bind(t.Context(), &http.Server{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Serve(t.Context()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Serve after Close = %v", err)
	}
}
