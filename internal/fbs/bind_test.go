package fbs

import (
	"testing"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func TestBindToolLoopback(t *testing.T) {
	s := &Server{bind: "127.0.0.1"}
	bound, err := s.BindTool(t.Context(), config.Tool{Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	if err := bound.Close(); err != nil {
		t.Fatal(err)
	}
}
