package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConfigPutRequiresExplicitSwitchID(t *testing.T) {
	for _, tc := range []struct {
		field string
		want  int
	}{
		{"", -1}, {`,"switch_id":null`, -1}, {`,"switch_id":""`, -1},
		{`,"switch_id":"0"`, -1}, {`,"switch_id":-1`, -1}, {`,"switch_id":0.1`, -1},
		{`,"switch_id":9007199254740992`, -1}, {`,"switch_id":2,"switch_id":0`, -1},
		{`,"switch_id":0`, 0}, {`,"switch_id":2`, 2},
	} {
		t.Run(tc.field, func(t *testing.T) {
			store := &fuzzValidatingStore{}
			server := newFuzzAdminServer(store)
			body := `{"tools":[{"interlock_name":"T","ip":"fixture.invalid","port":8081` + tc.field + `}]}`
			rec := httptest.NewRecorder()
			server.handleConfig(rec, httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(body)))
			if tc.want < 0 {
				if rec.Code != http.StatusBadRequest || store.updateCalls != 0 {
					t.Fatalf("got %d, %d mutations", rec.Code, store.updateCalls)
				}
			} else if rec.Code != http.StatusOK || !store.committed || store.cfg.Tools[0].SwitchID != tc.want {
				t.Fatalf("PUT %d %s, expected ID %d", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}
