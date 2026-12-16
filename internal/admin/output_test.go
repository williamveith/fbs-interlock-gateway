package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	"github.com/williamveith/fbs-interlock-gateway/internal/status"
)

func TestOutputAgeBoundary(t *testing.T) {
	now := time.Now().UTC()
	for _, source := range []status.OutputSource{status.Observed, status.Acknowledged} {
		row := status.ToolStatus{Enabled: true, Connected: true, OutputSource: source, UpdatedAt: now}
		if outputStale(row, now.Add(time.Minute-time.Nanosecond)) || !outputStale(row, now.Add(time.Minute)) {
			t.Fatalf("incorrect freshness boundary for %s", source)
		}
	}
	failure := status.ToolStatus{Enabled: true, OutputSource: status.Fallback, UpdatedAt: now}
	if outputStale(failure, now.Add(time.Hour)) {
		t.Fatal("an old failure is still a fallback")
	}
}

func TestStatusAPIReportsEvidenceWithoutRefreshingTimestamps(t *testing.T) {
	tools := []config.Tool{{Port: 8081, Enabled: true}, {Port: 8082}, {Port: 8083, Enabled: true}, {Port: 8084, Enabled: true}, {Port: 8085, Enabled: true}}
	store := &fakeConfigStore{cfg: config.Config{Tools: tools}}
	server := newTestAdminServer("127.0.0.1:0", store, fakeStatusClient{}, nil)
	cache := server.statusStore
	cache.RecordSuccess(tools[2], false, cache.NextRevision())
	cache.RecordAcknowledgment(tools[3], true, cache.NextRevision())
	cache.RecordFailure(tools[4], true, errors.New("offline"), cache.NextRevision())
	before := cache.Snapshot()
	for range 2 {
		res := httptest.NewRecorder()
		server.handleStatus(res, httptest.NewRequest(http.MethodGet, "/api/status", nil))
		var rows []struct {
			Source    string     `json:"output_source"`
			UpdatedAt *time.Time `json:"updated_at"`
			Stale     *bool      `json:"output_stale"`
			Output    bool       `json:"output"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) != len(tools) {
			t.Fatal("missing rows")
		}
		for i, want := range []string{"not_observed", "disabled", "observed", "acknowledged", "fallback"} {
			got := rows[i]
			if got.Source != want || got.Stale == nil || *got.Stale || got.Output != before[i].Output {
				t.Fatalf("unexpected %s response: %+v", want, got)
			}
			if i < 2 {
				if got.UpdatedAt != nil {
					t.Fatalf("unexpected timestamp for %s", want)
				}
			} else if got.UpdatedAt == nil || !got.UpdatedAt.Equal(before[i].UpdatedAt) {
				t.Fatalf("missing or changed %s timestamp", want)
			}
		}
	}
}
