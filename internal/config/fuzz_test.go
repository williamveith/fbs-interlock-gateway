package config

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// FuzzConfigValidation tests boundary ports, normalized protocols, duplicate
// resources and the distinction between all-tools and enabled-tools validation.
// It constructs useful configs instead of almost exclusively fuzzing invalid
// random JSON/YAML that is rejected before reaching these rules.
func FuzzConfigValidation(f *testing.F) {
	for _, seed := range []struct {
		port                            uint16
		protocol                        string
		duplicate, enabled, completeTLS bool
	}{
		{8081, "http", false, true, false},
		{8981, " HTTPS ", false, true, true},
		{8081, "https", false, true, false},
		{8081, "http", true, true, false},
		{8981, "http", true, false, false},
		{8080, "https", false, false, false},
		{8982, "ftp", false, true, true},
	} {
		f.Add(seed.port, seed.protocol, seed.duplicate, seed.enabled, seed.completeTLS)
	}
	f.Fuzz(func(t *testing.T, port uint16, protocol string, duplicate, enabled, completeTLS bool) {
		if len(protocol) > 256 {
			t.Skip()
		}
		first := Tool{InterlockName: "TOOL-A", IP: "192.0.2.10", Port: int(port), SwitchID: 0, Enabled: true}
		secondPort := int(port) + 1
		if duplicate {
			secondPort = int(port)
		}
		second := Tool{InterlockName: "TOOL-B", IP: "192.0.2.11", Port: secondPort, Protocol: protocol, SwitchID: 0, Enabled: enabled}
		cfg := Config{Tools: []Tool{first, second}}
		if completeTLS {
			cfg.Defaults.ShellyTLS = ShellyTLSConfig{"ca.pem", "client.pem", "key.pem"}
		}
		before := Clone(cfg)
		fullErr := Validate(cfg)
		enabledErr := ValidateEnabledTools(cfg)
		if !reflect.DeepEqual(cfg, before) {
			t.Fatal("validation mutated its argument")
		}
		firstValid := first.Port >= MinToolPort && first.Port <= MaxToolPort
		secondValid := second.Port >= MinToolPort && second.Port <= MaxToolPort
		proto := ToolProtocol(second)
		protocolValid := proto == "http" || proto == "https"
		needsTLS := proto == "https" && !completeTLS
		wantFull := firstValid && secondValid && protocolValid && !duplicate && !needsTLS
		if (fullErr == nil) != wantFull {
			t.Fatalf("Validate: nil=%t want=%t config=%+v error=%v", fullErr == nil, wantFull, cfg, fullErr)
		}
		wantEnabled := firstValid
		if enabled {
			wantEnabled = wantFull
		}
		if (enabledErr == nil) != wantEnabled {
			t.Fatalf("ValidateEnabledTools: nil=%t want=%t config=%+v error=%v", enabledErr == nil, wantEnabled, cfg, enabledErr)
		}
	})
}

// Tool-level input is fuzzed separately, including untrusted names, hosts,
// negative switch IDs, ports outside the assigned interval and protocols.
func FuzzConfigValidateTool(f *testing.F) {
	f.Add("TOOL", "192.0.2.10", "http", int32(8081), int32(0))
	f.Add("  ", "192.0.2.10", "http", int32(8081), int32(0))
	f.Add("TOOL", "", "http", int32(8081), int32(0))
	f.Add("TOOL", "https://example.test", "http", int32(8081), int32(0))
	f.Add("TOOL", "example.test", "ftp", int32(8981), int32(0))
	f.Add("TOOL", "example.test", "HTTPS", int32(8981), int32(-1))
	f.Fuzz(func(t *testing.T, name, host, protocol string, port, switchID int32) {
		if len(name)+len(host)+len(protocol) > 4096 {
			t.Skip()
		}
		tool := Tool{InterlockName: name, IP: host, Protocol: protocol, Port: int(port), SwitchID: int(switchID)}
		err := ValidateTool(tool)
		wantValid := strings.TrimSpace(name) != "" &&
			port >= MinToolPort && port <= MaxToolPort &&
			strings.TrimSpace(host) != "" && !strings.Contains(host, "://") &&
			switchID >= 0 && (ToolProtocol(tool) == "http" || ToolProtocol(tool) == "https")
		if (err == nil) != wantValid {
			t.Fatalf("ValidateTool: nil=%t want=%t tool=%+v err=%v", err == nil, wantValid, tool, err)
		}
	})
}

func FuzzConfigCloneIsolation(f *testing.F) {
	f.Add("name", "user", "secret", true, true)
	f.Add("", "", "", false, false)
	f.Add("a\x00b", "u\n", "p\xff", true, false)
	f.Fuzz(func(t *testing.T, name, username, password string, includeUsername, includePassword bool) {
		if len(name)+len(username)+len(password) > 8192 {
			t.Skip()
		}
		original := Config{Bind: "127.0.0.1", Tools: []Tool{{InterlockName: name, IP: "example.test", Port: 8081}}}
		if includeUsername {
			original.Tools[0].Username = &username
		}
		if includePassword {
			original.Tools[0].Password = &password
		}
		before := original
		cloned := Clone(original)
		if !reflect.DeepEqual(original, cloned) {
			t.Fatal("clone changed values")
		}
		cloned.Tools[0].InterlockName = "CHANGED"
		cloned.Tools[0].Port = 8981
		if cloned.Tools[0].Username != nil {
			*cloned.Tools[0].Username = "changed-user"
		}
		if cloned.Tools[0].Password != nil {
			*cloned.Tools[0].Password = "changed-password"
		}
		if original.Tools[0].InterlockName != name || original.Tools[0].Port != 8081 {
			t.Fatal("clone aliases original tool slice")
		}
		if includeUsername && username != *original.Tools[0].Username {
			t.Fatal("clone aliases username")
		}
		if includePassword && password != *original.Tools[0].Password {
			t.Fatal("clone aliases password")
		}
		if !reflect.DeepEqual(original, before) {
			t.Fatal("clone mutated source")
		}
	})
}

// FuzzConfigYAMLLoad exercises the production YAML parser,
// TLS path normalization and validation without filesystem I/O.
func FuzzConfigYAMLLoad(f *testing.F) {
	f.Add([]byte("bind: 127.0.0.1\ntools: []\n"))
	f.Add([]byte("defaults:\n  shelly_tls:\n    server_ca_file: ./tls/ca.pem\n    client_cert_file: ./tls/client.pem\n    client_key_file: ./tls/client.key\ntools: []\n"))
	f.Add([]byte("tools:\n - interlock_name: tool\n   ip: 192.0.2.10\n   port: 8081\n   enabled: true\n"))
	f.Add([]byte("tools: [{interlock_name: tool, ip: 192.0.2.10, port: 8081, switch_id: 0, enabled: true}]\n"))
	f.Add([]byte("tools: [null]\n"))
	f.Add([]byte("tools: []\n---\ntools: []\n"))
	f.Add([]byte("tools: [\n"))
	f.Add([]byte("a: &a [*a]\ntools: []\n"))
	f.Add([]byte("tools: !!binary AAEC\n"))

	configDir := "/fuzz-config"
	if filepath.Separator == '\\' {
		configDir = `C:\fuzz-config`
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 8192 {
			t.Skip()
		}

		cfg, err := decodeConfig(data, configDir)
		if err != nil {
			return
		}
		if cfg.Tools == nil {
			t.Fatal("accepted YAML without a tool list")
		}

		for _, p := range []string{
			cfg.Defaults.ShellyTLS.ServerCAFile,
			cfg.Defaults.ShellyTLS.ClientCertFile,
			cfg.Defaults.ShellyTLS.ClientKeyFile,
		} {
			if p != "" && !filepath.IsAbs(p) {
				t.Fatalf("accepted relative TLS path %q", p)
			}
		}

		_ = Validate(cfg)
	})
}
