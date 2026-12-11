package fbs

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// FuzzFBSHTTPWire also exercises Go's HTTP request parser and ServeMux,
// not only the handler invoked directly by FuzzFBSRequestHandling.
func FuzzFBSHTTPWire(f *testing.F) {
	for _, seed := range []struct{ method, target, body string }{
		{"GET", "/on", ""}, {"GET", "/off", ""},
		{"GET", "/status", ""}, {"GET", "/status?x=y", ""},
		{"POST", "/on", ""}, {"HEAD", "/status", ""},
		{"GET", "//on", ""}, {"GET", "/on/../off", ""},
		{"GET", "/%6fn", ""}, {"GET", "/%2e%2e/on", ""},
		{"GET", "/off?", "payload"}, {"GET", "/%00", ""},
		{"GET", "/on", "binary\x00body"},
	} {
		f.Add(seed.method, seed.target, []byte(seed.body), false, true)
	}

	previous := log.Writer()
	log.SetOutput(io.Discard)
	f.Cleanup(func() { log.SetOutput(previous) })

	f.Fuzz(func(t *testing.T, method, target string, body []byte, safeOutput, statusOutput bool) {
		if len(method) > 32 || len(target) > 2048 || len(body) > 2048 {
			t.Skip()
		}
		// Intentionally parse a wire-format request to expose URL escaping,
		// path cleaning, query handling, and malformed request lines.
		raw := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: gateway.example\r\nContent-Length: %d\r\n\r\n", method, target, len(body))
		requestBytes := append([]byte(raw), body...)
		req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(requestBytes)))
		if err != nil {
			return
		} // Correctly rejected by the HTTP parser.
		defer req.Body.Close()

		client := &fuzzShellyClient{statusOutput: statusOutput}
		recorder := &fuzzStatusRecorder{}
		server := NewServer("127.0.0.1", safeOutput, client, recorder)
		tool := testTool()
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { server.handleFBSRequest(w, r, tool) })

		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)

		// Regardless of how a target was encoded or normalized, these never
		// reach a device or shared status.
		if req.Method != http.MethodGet || req.URL.RawQuery != "" {
			if client.getCalls != 0 || len(client.setCalls) != 0 || recorder.nextRevisionCalls != 0 {
				t.Fatalf("invalid method/query caused device activity: %s %s", req.Method, req.URL)
			}
			return
		}

		operations := client.getCalls + len(client.setCalls)
		if operations > 1 || recorder.nextRevisionCalls > 1 {
			t.Fatalf("one HTTP request caused multiple operations: GET %s", req.URL)
		}
		if operations == 0 {
			if recorder.nextRevisionCalls != 0 {
				t.Fatal("status mutated without device operation")
			}
			return // Mux can redirect canonicalization or reject an unknown path.
		}
		if recorder.nextRevisionCalls != 1 {
			t.Fatal("device operation without status revision")
		}
		switch req.URL.Path {
		case "/on":
			if len(client.setCalls) != 1 || !client.setCalls[0] {
				t.Fatal("/on did not call Set(true)")
			}
		case "/off":
			if len(client.setCalls) != 1 || client.setCalls[0] {
				t.Fatal("/off did not call Set(false)")
			}
		case "/status":
			if client.getCalls != 1 {
				t.Fatal("/status did not call GetStatus")
			}
		default:
			t.Fatalf("unknown route %q invoked Shelly", req.URL.Path)
		}
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"Success":1`) {
			t.Fatalf("successful operation returned %d: %q", res.Code, res.Body.String())
		}
	})
}
