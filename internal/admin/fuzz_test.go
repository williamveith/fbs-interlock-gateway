package admin

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/williamveith/fbs-interlock-gateway/internal/config"
	statusstore "github.com/williamveith/fbs-interlock-gateway/internal/status"
)

const maxAdminFuzzInputBytes = 64 << 10

func newFuzzAdminServer(store *fuzzValidatingStore) *Server {
	store.active = config.Clone(store.cfg)
	return New("127.0.0.1:0", store, fakeStatusClient{}, statusstore.New(store.ConfigSnapshot(), config.SafeOutput(store.cfg)), nil)
}

// fuzzValidatingStore has the same validation/commit boundary as the gateway's
// EditConfig: syntactically valid JSON is not necessarily a valid config.
// Unlike fakeConfigStore, it cannot "persist" an invalid configuration.
type fuzzValidatingStore struct {
	cfg             config.Config
	active          config.Config
	attempted       config.Config
	updateCalls     int
	committed       bool
	failPersistence bool
}

func (s *fuzzValidatingStore) ConfigSnapshot() config.Config       { return config.Clone(s.cfg) }
func (s *fuzzValidatingStore) ActiveConfigSnapshot() config.Config { return config.Clone(s.active) }
func (s *fuzzValidatingStore) RestartRequired() bool               { return s.committed }
func (s *fuzzValidatingStore) EditorSnapshot() (config.Config, string) {
	return s.ConfigSnapshot(), "initial"
}
func (s *fuzzValidatingStore) EditConfig(_ context.Context, _ string, edit func(config.Config) config.Config) (string, error) {
	updated := edit(s.ConfigSnapshot())
	s.updateCalls++
	config.ApplyDefaults(&updated)
	updated = config.Clone(updated)
	s.attempted = updated
	if err := config.Validate(updated); err != nil {
		return "", err
	}
	if s.failPersistence {
		return "", errors.New("simulated persistence failure")
	}
	s.cfg = updated
	s.committed = true
	return "saved", nil
}

// FuzzAdminConfigPut exercises the actual config handler and a validation-aware
// in-memory store. It verifies that invalid/oversized/multiple JSON values and
// invalid configurations never commit, and valid updates survive normalization.
func FuzzAdminConfigPut(f *testing.F) {
	seeds := [][]byte{
		[]byte(`{"bind":"127.0.0.1","defaults":{},"tools":[]}`),
		[]byte(`{"bind":" 127.0.0.1 ","defaults":{"timeout_ms":3000,"safe_state_on_error":"off"},"tools":[{"interlock_name":" TOOL-1 ","ip":" 192.0.2.10 ","protocol":" HTTP ","port":8081,"switch_id":0,"enabled":true}]}`),
		[]byte(`{"bind":"127.0.0.1","defaults":{"shelly_tls":{"server_ca_file":"ca.pem","client_cert_file":"client.pem","client_key_file":"key.pem"}},"tools":[{"interlock_name":"TLS","ip":"example.test","protocol":"https","port":8981,"switch_id":1,"enabled":true}]}`),
		[]byte(`{"bind":"127.0.0.1","defaults":{},"tools":[{"interlock_name":"A","ip":"a.test","port":8081,"switch_id":0},{"interlock_name":"B","ip":"b.test","port":8081,"switch_id":0}]}`),
		[]byte(`{"bind":"127.0.0.1","defaults":{},"tools":[{"interlock_name":"A","ip":"a.test","port":8080,"switch_id":0}]}`),
		[]byte(`{"bind":"127.0.0.1","defaults":{},"tools":[{"interlock_name":"A","ip":"a.test","port":8081,"switch_id":0,"protocol":"https"}]}`),
		[]byte(`{"bind":"127.0.0.1","defaults":{},"tools":[],"unknown":true}`),
		[]byte(`{"bind":"127.0.0.1","defaults":{},"tools":[]} {}`),
		[]byte(`{"bind":"127.0.0.1","defaults":{},"tools":[]} trailing`),
		[]byte(`{"bind":"127.0.0.1","defaults":{},"tools":[],"tools":[]}`),
		[]byte(`{"bind":`), []byte(`null`), []byte(`[]`), {},
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, body []byte) {
		// The fuzz harness stays fast; a separate deterministic test covers the
		// actual 1 MiB request-size boundary.
		if len(body) > maxAdminFuzzInputBytes {
			t.Skip()
		}
		store := &fuzzValidatingStore{cfg: config.Config{Bind: "before", Tools: []config.Tool{}}}
		server := newFuzzAdminServer(store)
		request := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(body))
		response := httptest.NewRecorder()
		server.handleConfig(response, request)

		if got := response.Header().Get("Cache-Control"); got != "no-store, max-age=0" {
			t.Fatalf("Cache-Control = %q", got)
		}
		if got := response.Header().Get("Pragma"); got != "no-cache" {
			t.Fatalf("Pragma = %q", got)
		}
		if store.updateCalls > 1 {
			t.Fatalf("EditConfig called %d times", store.updateCalls)
		}

		switch response.Code {
		case http.StatusOK:
			if store.updateCalls != 1 || !store.committed {
				t.Fatal("successful save did not commit exactly once")
			}
			if err := config.Validate(store.cfg); err != nil {
				t.Fatalf("saved invalid config: %v", err)
			}
			if !reflect.DeepEqual(store.cfg, store.attempted) {
				t.Fatal("persisted config does not match validated update")
			}
			var result map[string]bool
			decoder := json.NewDecoder(response.Body)
			if err := decoder.Decode(&result); err != nil {
				t.Fatalf("invalid success JSON: %v", err)
			}
			if len(result) != 2 || !result["saved"] || !result["restart_required"] {
				t.Fatalf("unexpected success response: %#v", result)
			}
			if got := response.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
				t.Fatalf("success content type: %q", got)
			}
		case http.StatusBadRequest:
			if store.committed {
				t.Fatal("rejected request changed persisted configuration")
			}
			if !reflect.DeepEqual(store.cfg, (config.Config{Bind: "before", Tools: []config.Tool{}})) {
				t.Fatal("rejected request mutated current configuration")
			}
			if store.updateCalls == 1 && config.Validate(store.attempted) == nil {
				t.Fatal("handler rejected a valid configuration without a simulated storage error")
			}
			if store.updateCalls == 0 && !json.Valid(body) {
				return
			} // malformed JSON is expected
		default:
			t.Fatalf("PUT /api/config status %d for %q", response.Code, body)
		}
	})
}

// Confirms a storage failure never returns HTTP 200 or alters the current
// configuration, even when the request itself is valid.
func TestAdminConfigPutPersistenceFailure(t *testing.T) {
	store := &fuzzValidatingStore{cfg: config.Config{Bind: "before"}, failPersistence: true}
	server := newFuzzAdminServer(store)
	req := httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(`{"bind":"127.0.0.1","tools":[]}`))
	response := httptest.NewRecorder()
	server.handleConfig(response, req)
	if response.Code != http.StatusBadRequest || store.committed || store.cfg.Bind != "before" || store.updateCalls != 1 {
		t.Fatalf("persistence failure: status=%d committed=%v cfg=%+v calls=%d", response.Code, store.committed, store.cfg, store.updateCalls)
	}
}

func TestAdminConfigPutSizeLimit(t *testing.T) {
	// This is deliberately a unit test rather than a large fuzz seed.
	store := &fuzzValidatingStore{}
	server := newFuzzAdminServer(store)
	body := bytes.Repeat([]byte(" "), maxConfigRequestBytes+1)
	req := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(body))
	response := httptest.NewRecorder()
	server.handleConfig(response, req)
	if response.Code != http.StatusBadRequest || store.updateCalls != 0 {
		t.Fatalf("oversized request: status=%d updates=%d", response.Code, store.updateCalls)
	}
}

func TestAdminConfigPutRejectsNullOrMissingTools(t *testing.T) {
	for _, body := range []string{`null`, `{}`, `{"bind":"127.0.0.1"}`, `{"tools":null}`} {
		t.Run(body, func(t *testing.T) {
			store := &fuzzValidatingStore{cfg: config.Config{Bind: "before", Tools: []config.Tool{{InterlockName: "EXISTING", IP: "192.0.2.10", Port: 8081, Enabled: true}}}}
			server := newFuzzAdminServer(store)
			req := httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(body))
			response := httptest.NewRecorder()
			server.handleConfig(response, req)
			if response.Code != http.StatusBadRequest || store.updateCalls != 0 || len(store.cfg.Tools) != 1 {
				t.Fatalf("body=%s status=%d updates=%d tools=%v", body, response.Code, store.updateCalls, store.cfg.Tools)
			}
		})
	}
}

// FuzzAdminPasswordSemantics protects the most security-sensitive part of the
// admin config transformation: an omitted/blank password preserves an existing
// secret by normalized tool name first and then by port, while an explicit new
// password replaces it and clear_password always removes it.
func FuzzAdminPasswordSemantics(f *testing.F) {
	f.Add(
		"EQU-TEST-01",
		" equ-test-01 ",
		"old-password",
		"",
		8081,
		8082,
		true,
		false,
		false,
	)
	f.Add(
		"OLD-NAME",
		"NEW-NAME",
		"old-password",
		" new-password ",
		8081,
		8082,
		true,
		true,
		false,
	)
	f.Add(
		"OLD-NAME",
		"NEW-NAME",
		"old-password",
		"replacement",
		8081,
		8081,
		true,
		true,
		true,
	)
	f.Add(
		"OLD-NAME",
		"NEW-NAME",
		"",
		"",
		8081,
		8081,
		false,
		false,
		false,
	)

	f.Fuzz(func(
		t *testing.T,
		currentName string,
		incomingName string,
		currentPassword string,
		incomingPassword string,
		currentPort int,
		incomingPort int,
		currentPasswordSet bool,
		sendPassword bool,
		clearPassword bool,
	) {
		if len(currentName)+len(incomingName)+
			len(currentPassword)+len(incomingPassword) > maxAdminFuzzInputBytes {
			t.Skip()
		}

		var storedPassword *string
		if currentPasswordSet {
			storedPassword = &currentPassword
		}

		current := config.Config{
			Tools: []config.Tool{
				{
					InterlockName: currentName,
					Port:          currentPort,
					Password:      storedPassword,
				},
			},
		}

		var suppliedPassword *string
		if sendPassword {
			suppliedPassword = &incomingPassword
		}

		request := adminConfigRequest{
			Bind: " 127.0.0.1:18090 ",
			Tools: []adminToolRequest{
				{
					InterlockName: incomingName,
					IP:            " 192.0.2.10 ",
					Protocol:      " HTTPS ",
					Port:          incomingPort,
					Password:      suppliedPassword,
					ClearPassword: clearPassword,
					Enabled:       true,
				},
			},
		}

		updated := buildUpdatedConfig(current, request)
		if len(updated.Tools) != 1 {
			t.Fatalf("updated tool count = %d, want 1", len(updated.Tools))
		}

		got := updated.Tools[0].Password
		wantSet, want := expectedAdminPassword(
			currentName,
			incomingName,
			currentPassword,
			incomingPassword,
			currentPort,
			incomingPort,
			currentPasswordSet,
			sendPassword,
			clearPassword,
		)

		if !wantSet {
			if got != nil {
				t.Fatalf("password = %q, want nil", *got)
			}
			return
		}

		if got == nil {
			t.Fatalf("password = nil, want %q", want)
		}
		if *got != want {
			t.Fatalf("password = %q, want %q", *got, want)
		}
		// A saved password must not alias an old/current or incoming pointer.
		if got == storedPassword && storedPassword != nil {
			t.Fatal("updated password aliases stored password")
		}
		if got == suppliedPassword && suppliedPassword != nil {
			t.Fatal("updated password aliases incoming request")
		}
		*got = "mutated-after-build"
		if storedPassword != nil && *storedPassword != currentPassword {
			t.Fatal("mutating update changed old secret")
		}
		if suppliedPassword != nil && *suppliedPassword != incomingPassword {
			t.Fatal("mutating update changed request secret")
		}
	})
}

func expectedAdminPassword(
	currentName string,
	incomingName string,
	currentPassword string,
	incomingPassword string,
	currentPort int,
	incomingPort int,
	currentPasswordSet bool,
	sendPassword bool,
	clearPassword bool,
) (bool, string) {
	if clearPassword {
		return false, ""
	}

	if sendPassword {
		trimmed := strings.TrimSpace(incomingPassword)
		if trimmed != "" {
			return true, trimmed
		}
	}

	normalizedIncomingName := strings.ToLower(strings.TrimSpace(incomingName))
	normalizedCurrentName := strings.ToLower(strings.TrimSpace(currentName))
	preserveByName := normalizedIncomingName != "" &&
		normalizedIncomingName == normalizedCurrentName
	preserveByPort := incomingPort == currentPort

	if currentPasswordSet && (preserveByName || preserveByPort) {
		return true, currentPassword
	}

	return false, ""
}

// FuzzAdminRequestProtection composes the same security middleware order used
// by Run and checks that arbitrary Host/Origin/Sec-Fetch-Site values cannot
// reach the protected handler unless they satisfy the admin request policy.
func FuzzAdminRequestProtection(f *testing.F) {
	f.Add("GET", "localhost:18090", "", "")
	f.Add("PUT", "localhost:18090", "http://localhost:18090", "same-origin")
	f.Add("POST", "127.0.0.1:18090", "https://evil.example", "cross-site")
	f.Add("DELETE", "evil.example:18090", "", "")
	f.Add("OPTIONS", "LOCALHOST:18090", "https://evil.example", "cross-site")
	f.Add("POST", "localhost:18090", "http://localhost:18090/", "same-origin")
	f.Add("POST", "localhost:18090", "http://localhost:18090/path", "same-origin")
	f.Add("POST", "localhost:18090", "http://user@localhost:18090", "same-origin")
	f.Add("POST", "localhost:18090", "http://localhost:18090?x=1", "same-origin")
	f.Add("POST", "localhost:18090", "http://localhost:18090#fragment", "same-origin")
	f.Add("POST", "localhost:18090", "null", "same-site")
	f.Add("POST", "127.0.0.1:18090", "http://127.0.0.1:18090", "cross-site")
	f.Add("POST", "localhost:18090", "http://LOCALHOST:18090", "same-origin")
	f.Add("POST", "localhost:18090", "hTtp://LOCALHOST:18090", "same\xe9gr-oin")

	f.Fuzz(func(
		t *testing.T,
		method string,
		host string,
		origin string,
		secFetchSite string,
	) {
		if len(method)+len(host)+len(origin)+len(secFetchSite) >
			maxAdminFuzzInputBytes {
			t.Skip()
		}

		server := &Server{}
		reached := false

		leaf := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reached = true
			w.WriteHeader(http.StatusNoContent)
		})

		var handler http.Handler = leaf
		handler = server.crossSiteProtectionMiddleware(handler)
		handler = hostValidationMiddleware(handler)
		handler = server.securityHeadersMiddleware(handler)

		request := &http.Request{
			Method: method,
			URL: &url.URL{
				Path: "/api/config",
			},
			Host:   host,
			Header: make(http.Header),
			Body:   http.NoBody,
		}
		request.Header.Set("Origin", origin)
		request.Header.Set("Sec-Fetch-Site", secFetchSite)

		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)

		wantReached := adminFuzzRequestAllowed(
			method,
			host,
			origin,
			secFetchSite,
		)

		if reached != wantReached {
			t.Fatalf(
				"handler reached = %v, want %v (method=%q host=%q origin=%q Sec-Fetch-Site=%q status=%d)",
				reached,
				wantReached,
				method,
				host,
				origin,
				secFetchSite,
				response.Code,
			)
		}

		if reached && response.Code != http.StatusNoContent {
			t.Fatalf("allowed request status = %d, want %d", response.Code, http.StatusNoContent)
		}
		if !reached && response.Code != http.StatusForbidden {
			t.Fatalf("rejected request status = %d, want %d", response.Code, http.StatusForbidden)
		}

		for _, header := range []string{
			"X-Content-Type-Options",
			"X-Frame-Options",
			"Referrer-Policy",
			"Permissions-Policy",
			"Content-Security-Policy",
		} {
			if response.Header().Get(header) == "" {
				t.Fatalf("security response omitted %s", header)
			}
		}
	})
}

// This is intentionally an independent, strict origin-format policy oracle:
// serialized browser Origin values are scheme://authority ONLY (no URL path,
// userinfo, fragment or query). Do not copy originMatchesRequest's url.Parse.
func adminFuzzRequestAllowed(method, host, origin, secFetchSite string) bool {
	normalizedHost := strings.ToLower(strings.Trim(host, " \t"))

	if normalizedHost != "127.0.0.1:18090" &&
		normalizedHost != "localhost:18090" {
		return false
	}

	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}

	if strings.EqualFold(secFetchSite, "cross-site") {
		return false
	}

	normalizedOrigin := strings.ToLower(strings.TrimSpace(origin))

	if normalizedOrigin == "" {
		return true
	}

	return normalizedOrigin == "http://"+normalizedHost ||
		normalizedOrigin == "https://"+normalizedHost
}

// Verify that preserving secrets for an existing tool prioritizes the stable
// tool name even when ports are swapped across two tools.
func FuzzAdminPasswordsAcrossPortChanges(f *testing.F) {
	f.Add("ONE", "TWO", "pass-one", "pass-two", true)
	f.Add(" A ", " B ", "s3cret-a", "s3cret-b", false)
	f.Fuzz(func(t *testing.T, firstName, secondName, firstPassword, secondPassword string, swap bool) {
		if len(firstName)+len(secondName)+len(firstPassword)+len(secondPassword) > maxAdminFuzzInputBytes {
			t.Skip()
		}
		nameA, nameB := normalizeToolName(firstName), normalizeToolName(secondName)
		if nameA == "" || nameB == "" || nameA == nameB {
			t.Skip()
		}
		current := config.Config{Tools: []config.Tool{
			{InterlockName: firstName, Port: 8081, Password: &firstPassword},
			{InterlockName: secondName, Port: 8082, Password: &secondPassword},
		}}
		portA, portB := 8081, 8082
		if swap {
			portA, portB = portB, portA
		}
		request := adminConfigRequest{Tools: []adminToolRequest{
			{InterlockName: firstName, Port: portA},
			{InterlockName: secondName, Port: portB},
		}}
		updated := buildUpdatedConfig(current, request)
		if len(updated.Tools) != 2 || updated.Tools[0].Password == nil || updated.Tools[1].Password == nil {
			t.Fatal("lost password during port reassignment")
		}
		if *updated.Tools[0].Password != firstPassword || *updated.Tools[1].Password != secondPassword {
			t.Fatalf("passwords followed ports instead of identities: %#v", updated.Tools)
		}
		if updated.Tools[0].Password == current.Tools[0].Password || updated.Tools[1].Password == current.Tools[1].Password {
			t.Fatal("secret pointers were shared")
		}
	})
}

// FuzzAdminPasswordsOnPortReuse ensures that a retained interlock reserves
// its previous identity before a new interlock can match the vacated port.
func FuzzAdminPasswordsOnPortReuse(f *testing.F) {
	f.Add("OLD", "NEW", "old-secret", "replacement", "new-secret", true, uint8(0), uint8(0))
	f.Add(" OLD ", "NEW", "old-secret", "replacement", "new-secret", true, uint8(3), uint8(0))
	f.Add("OLD", "NEW", "old-secret", "replacement", "new-secret", true, uint8(2), uint8(0))
	f.Add("OLD", "NEW", "old-secret", "replacement", "new-secret", true, uint8(0), uint8(2))
	f.Add("OLD", "NEW", "old-secret", "replacement", "new-secret", true, uint8(1), uint8(1))
	f.Add("OLD", "NEW", "", "replacement", "new-secret", false, uint8(0), uint8(0))
	f.Add("OLD", "NEW", "old-secret", "replacement", "new-secret", true, uint8(0), uint8(3))

	f.Fuzz(func(
		t *testing.T,
		oldName, newName, oldSecret, replacement, newSecret string,
		oldPasswordSet bool,
		movedMode, newMode uint8,
	) {
		if len(oldName)+len(newName)+len(oldSecret)+len(replacement)+len(newSecret) > maxAdminFuzzInputBytes {
			t.Skip()
		}
		oldKey := strings.ToLower(strings.TrimSpace(oldName))
		newKey := strings.ToLower(strings.TrimSpace(newName))
		if oldKey == "" || newKey == "" || oldKey == newKey {
			t.Skip()
		}

		var storedPassword *string
		if oldPasswordSet {
			storedPassword = &oldSecret
		}
		current := config.Config{Tools: []config.Tool{
			{InterlockName: oldName, Port: 8081, Password: storedPassword},
		}}

		// Exercise omitted, blank, explicit, and cleared passwords. Clearing
		// takes precedence even if the request also supplies a password.
		setPassword := func(tool *adminToolRequest, mode uint8, secret string) {
			switch mode % 4 {
			case 1:
				blank := "  "
				tool.Password = &blank
			case 2:
				tool.Password = &secret
			case 3:
				tool.Password = &secret
				tool.ClearPassword = true
			}
		}
		moved := adminToolRequest{InterlockName: oldKey, Port: 8083}
		added := adminToolRequest{InterlockName: newName, Port: 8081}
		setPassword(&moved, movedMode, replacement)
		setPassword(&added, newMode, newSecret)

		// The moved identity may retain its old password; the newly added
		// identity must never inherit it, regardless of the request order.
		wantMovedSet, wantMoved := expectedAdminPassword(
			oldName, moved.InterlockName, oldSecret, replacement,
			8081, moved.Port, oldPasswordSet, movedMode%4 == 2, moved.ClearPassword,
		)
		wantNewSet, wantNew := expectedAdminPassword(
			oldName, added.InterlockName, "", newSecret,
			8081, added.Port, false, newMode%4 == 2, added.ClearPassword,
		)

		for _, newFirst := range []bool{false, true} {
			request := adminConfigRequest{Tools: []adminToolRequest{moved, added}}
			movedIndex, newIndex := 0, 1
			if newFirst {
				request.Tools[0], request.Tools[1] = request.Tools[1], request.Tools[0]
				movedIndex, newIndex = 1, 0
			}

			updated := buildUpdatedConfig(current, request)
			if len(updated.Tools) != 2 {
				t.Fatalf("updated tool count = %d, want 2", len(updated.Tools))
			}
			checkPassword := func(index int, wantSet bool, want string) {
				t.Helper()
				got := updated.Tools[index].Password
				if !wantSet {
					if got != nil {
						t.Fatalf("tool %d unexpectedly has a password (newFirst=%t)", index, newFirst)
					}
					return
				}
				if got == nil || *got != want {
					t.Fatalf("tool %d has incorrect password (newFirst=%t)", index, newFirst)
				}
				if got == storedPassword || got == moved.Password || got == added.Password {
					t.Fatalf("tool %d shares a source password pointer", index)
				}
			}
			checkPassword(movedIndex, wantMovedSet, wantMoved)
			checkPassword(newIndex, wantNewSet, wantNew)
			if movedPassword := updated.Tools[movedIndex].Password; movedPassword != nil &&
				movedPassword == updated.Tools[newIndex].Password {
				t.Fatal("updated interlocks share a password pointer")
			}
		}
	})
}

// GET /api/config must never return actual passwords, even for unusual bytes
// and control characters. The response contains only password_set flags.
func FuzzAdminConfigGetOmitsPasswords(f *testing.F) {
	f.Add([]byte("secret"))
	f.Add([]byte{0, 1, 2, 10, 13, 34, 92, 255})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, arbitrary []byte) {
		if len(arbitrary) > 4096 {
			t.Skip()
		}
		secret := "SECRET_MARKER_" + hex.EncodeToString(arbitrary) + "_END"
		store := &fuzzValidatingStore{cfg: config.Config{Tools: []config.Tool{
			{InterlockName: "ALPHA", IP: "192.0.2.10", Port: 8081, Password: &secret, Enabled: true},
		}}}
		server := newFuzzAdminServer(store)
		request := httptest.NewRequest(http.MethodGet, "/api/config", nil)
		response := httptest.NewRecorder()
		server.handleConfig(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("GET status=%d", response.Code)
		}
		if bytes.Contains(response.Body.Bytes(), []byte(secret)) {
			t.Fatal("admin GET disclosed stored password")
		}
		var result struct {
			Tools []map[string]json.RawMessage `json:"tools"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Tools) != 1 {
			t.Fatalf("GET tool count = %d", len(result.Tools))
		}
		if _, ok := result.Tools[0]["password"]; ok {
			t.Fatal("response includes password field")
		}
		if string(result.Tools[0]["password_set"]) != "true" {
			t.Fatal("expected password_set=true without secret disclosure")
		}
	})
}
