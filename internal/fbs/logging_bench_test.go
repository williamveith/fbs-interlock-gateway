package fbs

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type benchmarkWriter struct{ header http.Header }

func (w benchmarkWriter) Header() http.Header       { return w.header }
func (benchmarkWriter) WriteHeader(int)             {}
func (benchmarkWriter) Write(b []byte) (int, error) { return len(b), nil }

// Use a normal log sink so log.Printf formats records even during benchmarks.
type benchmarkSink struct{}

func (benchmarkSink) Write(b []byte) (int, error) { return len(b), nil }

func BenchmarkFBSLogging(b *testing.B) {
	prev := log.Writer()
	log.SetOutput(benchmarkSink{})
	defer log.SetOutput(prev)
	server, _ := newTestServer(false, &fakeShellyClient{})
	handler := server.toolHandler(testTool())
	for _, test := range []struct{ name, target, body string }{
		{"status", "/status", ""},
		{"rejected_query", "/status?value=" + strings.Repeat("X", 1024), ""},
		{"unexpected_body", "/status", strings.Repeat("X", 64<<10)},
	} {
		b.Run(test.name, func(b *testing.B) {
			req := httptest.NewRequest(http.MethodGet, test.target, nil)
			reader := strings.NewReader(test.body)
			originalBody := io.NopCloser(reader)
			req.ContentLength = int64(len(test.body))
			w := benchmarkWriter{make(http.Header)}
			b.ReportAllocs()
			for b.Loop() {
				reader.Reset(test.body)
				req.Body = originalBody
				handler.ServeHTTP(w, req)
			}
		})
	}
}
