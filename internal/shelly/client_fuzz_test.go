package shelly

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
)

func FuzzDecodeSwitchStatus(f *testing.F) {
	for _, data := range [][]byte{
		[]byte(`{"id":0,"output":true}`),
		[]byte(`{"id":0,"output":false,"source":"init"}`),
		[]byte(`{"id":1,"output":true}`),
		[]byte(`{}`), []byte(`null`), []byte(`[]`),
		[]byte(`{"id":0}`), []byte(`{"output":false}`),
		[]byte(`{"id":null,"output":true}`),
		[]byte(`{"id":0,"output":null}`),
		[]byte(`{"id":0,"output":"true"}`),
		[]byte(`{"id":0,"output":0}`),
		[]byte(`{"id":0,"output":true}{} `),
		bytes.Repeat([]byte(" "), maxResponseBodyBytes+1),
	} {
		f.Add(data, int32(0))
	}
	f.Add([]byte(`{"id":1,"output":false}`), int32(1))

	f.Fuzz(func(t *testing.T, body []byte, switchID int32) {
		if len(body) > 8192 {
			t.Skip()
		}
		id := int(switchID)
		status, err := decodeSwitchStatus(body, id)
		if err != nil {
			if status != (SwitchStatus{}) {
				t.Fatalf("failed response returned nonzero status: %#v", status)
			}
			return
		}
		if len(body) > maxResponseBodyBytes || !json.Valid(body) {
			t.Fatalf("accepted invalid or oversized JSON (%d bytes)", len(body))
		}
		if status.ID != id {
			t.Fatalf("reported switch ID %d instead of requested %d", status.ID, id)
		}
		var fields struct {
			ID     *int  `json:"id"`
			Output *bool `json:"output"`
		}
		if err := json.Unmarshal(body, &fields); err != nil || fields.ID == nil || fields.Output == nil {
			t.Fatalf("accepted missing or malformed status fields: %q, err=%v", body, err)
		}
		if status.ID != *fields.ID || status.Output != *fields.Output {
			t.Fatalf("decoded %#v, want id=%d output=%t", status, *fields.ID, *fields.Output)
		}
		// Appended non-whitespace must never be ignored as a second JSON record.
		if _, err := decodeSwitchStatus(append(append([]byte(nil), body...), '!'), id); err == nil {
			t.Fatalf("accepted trailing garbage after valid status")
		}
		if id < int(^uint32(0)>>1) {
			if _, err := decodeSwitchStatus(body, id+1); err == nil {
				t.Fatal("accepted response for a different switch ID")
			}
		}
	})
}

type fuzzHTTPTransport func(*http.Request) (*http.Response, error)

func (fn fuzzHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

// FuzzShellyHTTPStatus runs the real client request path with an in-memory
// HTTP transport. No listener, DNS lookup, Shelly device, or network is used.
func FuzzShellyHTTPStatus(f *testing.F) {
	f.Add(uint16(200), []byte(`{"id":0,"output":true}`))
	f.Add(uint16(200), []byte(`{}`))
	f.Add(uint16(200), []byte(`{"id":1,"output":true}`))
	f.Add(uint16(204), []byte{})
	f.Add(uint16(400), []byte(`{"error":"invalid"}`))
	f.Add(uint16(503), []byte("unavailable"))
	f.Add(uint16(200), bytes.Repeat([]byte(" "), maxResponseBodyBytes+1))

	f.Fuzz(func(t *testing.T, rawStatus uint16, body []byte) {
		if len(body) > 8192 {
			t.Skip()
		}
		code := int(rawStatus)
		// 423 schedules a background recovery; 429 intentionally waits 2s.
		// Those behaviors are covered by deterministic client tests instead.
		if code < 200 || code > 599 || code == 423 || code == 429 {
			t.Skip()
		}

		client := NewClient(time.Second)
		client.http.Transport = fuzzHTTPTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || req.URL.Path != "/rpc/Switch.GetStatus" || req.URL.Query().Get("id") != "0" {
				t.Fatalf("unexpected Shelly request %s %s", req.Method, req.URL)
			}
			return &http.Response{
				StatusCode: code,
				Status:     fmt.Sprintf("%d %s", code, http.StatusText(code)),
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(body)),
				Request:    req,
			}, nil
		})
		tool := config.Tool{InterlockName: "FUZZ", IP: "192.0.2.1", Port: 8081, SwitchID: 0, Enabled: true}
		requestURL, err := rpcURL(tool, "Switch.GetStatus", url.Values{"id": {"0"}})
		if err != nil {
			t.Fatal(err)
		}
		got, err := client.getStatusOnceWithPriority(context.Background(), tool, requestURL, requestPriorityFBS)
		if code >= 300 {
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != code {
				t.Fatalf("status %d should return typed HTTPError, got=%v", code, err)
			}
			return
		}
		want, parseErr := decodeSwitchStatus(body, 0)
		if (err == nil) != (parseErr == nil) || !reflect.DeepEqual(got, want) {
			t.Fatalf("HTTP status decode differs from parser: got=%#v err=%v want=%#v err=%v", got, err, want, parseErr)
		}
	})
}

func FuzzRPCURL(f *testing.F) {
	f.Add("Switch.Set", "a&b", uint16(0), false)
	f.Add("Switch.GetStatus", "hello world", uint16(1), true)
	f.Add("", "", uint16(0), true)
	f.Add("../Shelly.Reboot?x=1", "?&#\"", uint16(100), false)
	f.Fuzz(func(t *testing.T, method, value string, rawID uint16, https bool) {
		if len(method) > 128 || len(value) > 1024 {
			t.Skip()
		}
		id := int(rawID)
		tool := config.Tool{IP: "192.0.2.25", SwitchID: id}
		if https {
			tool.Protocol = "https"
		}
		query := url.Values{"id": {strconv.Itoa(id)}, "value": {value}}
		got, err := rpcURL(tool, method, query)
		if strings.TrimSpace(method) == "" {
			if err == nil {
				t.Fatalf("accepted empty RPC method: %q", got)
			}
			return
		}
		if err != nil {
			t.Fatalf("valid host/method failed: %v", err)
		}
		u, err := url.Parse(got)
		if err != nil {
			t.Fatalf("RPC URL is not parseable: %q: %v", got, err)
		}
		wantScheme := "http"
		if https {
			wantScheme = "https"
		}
		if u.Scheme != wantScheme || u.Host != "192.0.2.25" || u.Path != "/rpc/"+method {
			t.Fatalf("unexpected RPC target: %#v", u)
		}
		if !reflect.DeepEqual(u.Query(), query) {
			t.Fatalf("query changed: got=%#v want=%#v", u.Query(), query)
		}
	})
}
