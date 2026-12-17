package fbs

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/shelly"
	"github.com/williamveith/fbs-interlock-gateway/internal/status"
)

// Exercise the wire decoder, the compatibility response and the actual shared
// record together. A valid reply in this table always reports or requests on.
func TestDeviceReplyEvidence(t *testing.T) {
	for _, tc := range []struct {
		path, reply string
		want        status.OutputSource
	}{
		{"/status", `{"id":0,"output":true,"aenergy":{"by_minute":[1,2]},"temperature":{"tC":25},"errors":[]}`, status.Observed},
		{"/status", `{"id":0,"output":true,"error":{"code":-1}}`, status.Fallback},
		{"/status", `{"code":-1,"id":0,"output":true}`, status.Fallback},
		{"/status", `{"id":0,"output":true,"Error":null}`, status.Fallback},
		{"/status", `{"id":1,"id":0,"output":true}`, status.Fallback},
		{"/status", `{"id":0,"ID":0,"output":true}`, status.Fallback},
		{"/status", `{"error":{"code":-1},"output":true,"id":0}`, status.Fallback},
		{"/status", `{"id":0,"output":true,"output":false}`, status.Fallback},
		{"/status", `{"id":0,"output":false,"output":true}`, status.Fallback},
		{"/status", `{"id":0,"output":true,"\u006futput":true}`, status.Fallback},
		{"/on", `{"was_on":false,"source":"HTTP"}`, status.Acknowledged},
		{"/on", `{"was_on":true,"was_on":true}`, status.Fallback},
		{"/on", `{"was_on":false,"was_on":true}`, status.Fallback},
		{"/on", `{"was_on":true,"WAS_ON":false}`, status.Fallback},
		{"/on", `{"was_on":false,"output":false}`, status.Fallback},
		{"/on", `{"was_on":false,"id":1}`, status.Fallback},
		{"/on", `{"was_on":false,"error":{"code":-1}}`, status.Fallback},
	} {
		t.Run(tc.path+tc.reply, func(t *testing.T) {
			var calls atomic.Int32
			device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				fmt.Fprint(w, tc.reply)
			}))
			defer device.Close()
			tool := config.Tool{Port: 8081, IP: strings.TrimPrefix(device.URL, "http://"), Enabled: true}
			store := status.New(config.Config{Tools: []config.Tool{tool}}, false)
			s := NewServer("127.0.0.1", false, shelly.NewClient(time.Second), store)
			rec := httptest.NewRecorder()
			s.toolHandler(tool).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			row := store.Snapshot()[0]
			ok := tc.want != status.Fallback
			body := `{"Success":1,"State":0}`
			if ok {
				body = `{"Success":1,"State":1}`
			}
			if rec.Code != http.StatusOK || rec.Body.String() != body || row.OutputSource != tc.want ||
				row.Connected != ok || row.Output != ok || (row.Error == "") != ok {
				t.Fatalf("FBS %d %s, status %+v, want %s", rec.Code, rec.Body.String(), row, tc.want)
			}
			if tc.path == "/on" && calls.Load() != 1 {
				t.Fatalf("command count %d", calls.Load())
			}
		})
	}
}
