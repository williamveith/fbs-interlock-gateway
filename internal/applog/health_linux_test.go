package applog

import (
	"os"
	"testing"
)

func TestStatmResidentField(t *testing.T) {
	if _, ok := statmRSS([]byte("35")); ok {
		t.Fatal("missing resident count accepted")
	}
	if n, ok := statmRSS([]byte("35 7")); !ok || n != 7*uint64(os.Getpagesize()) {
		t.Fatalf("resident bytes %d, valid %v", n, ok)
	}
}
