package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	MinToolPort = 8081
	MaxToolPort = 8981
	// MaxSwitchID keeps imported channel numbers exact in the Admin editor.
	MaxSwitchID  = 1<<53 - 1
	maxYAMLBytes = 4 << 20
)

type Config struct {
	Bind     string   `yaml:"bind" json:"bind"`
	Defaults Defaults `yaml:"defaults" json:"defaults"`
	Tools    []Tool   `yaml:"tools" json:"tools"`
}

type ShellyTLSConfig struct {
	ServerCAFile   string `yaml:"server_ca_file" json:"server_ca_file"`
	ClientCertFile string `yaml:"client_cert_file" json:"client_cert_file"`
	ClientKeyFile  string `yaml:"client_key_file" json:"client_key_file"`
}

type Defaults struct {
	TimeoutMS        int             `yaml:"timeout_ms" json:"timeout_ms"`
	SafeStateOnError string          `yaml:"safe_state_on_error" json:"safe_state_on_error"`
	ShellyTLS        ShellyTLSConfig `yaml:"shelly_tls,omitempty" json:"shelly_tls"`
}

type Tool struct {
	InterlockName string  `yaml:"interlock_name" json:"interlock_name"`
	IP            string  `yaml:"ip" json:"ip"`
	Protocol      string  `yaml:"protocol,omitempty" json:"protocol,omitempty"`
	Port          int     `yaml:"port" json:"port"`
	SwitchID      int     `yaml:"switch_id" json:"switch_id"`
	Username      *string `yaml:"username" json:"username"`
	Password      *string `yaml:"password" json:"password"`
	Enabled       bool    `yaml:"enabled" json:"enabled"`
}

func Clone(cfg Config) Config {
	cloned := cfg
	cloned.Tools = make([]Tool, len(cfg.Tools))

	for i, tool := range cfg.Tools {
		cloned.Tools[i] = tool
		cloned.Tools[i].Username = cloneString(tool.Username)
		cloned.Tools[i].Password = cloneString(tool.Password)
	}

	return cloned
}

func cloneString(value *string) *string {
	if value == nil {
		return nil
	}

	cloned := *value
	return &cloned
}

func Load(path string) (Config, error) {
	absoluteConfigPath, err := filepath.Abs(path)
	if err != nil {
		return Config{}, fmt.Errorf(
			"resolve config path %q: %w",
			path,
			err,
		)
	}

	info, err := os.Stat(absoluteConfigPath)
	if err != nil {
		return Config{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxYAMLBytes {
		return Config{}, errors.New("expected a regular YAML file of at most 4 MiB")
	}
	f, err := os.Open(absoluteConfigPath)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxYAMLBytes+1))
	if err != nil {
		return Config{}, err
	}

	return decodeConfig(data, filepath.Dir(absoluteConfigPath))
}

// Keep presence information at the YAML boundary. Decoding directly into
// Tool would default a missing switch_id to zero and truncate fractional IDs.
type yamlTool struct {
	InterlockName string       `yaml:"interlock_name"`
	IP            string       `yaml:"ip"`
	Protocol      string       `yaml:"protocol"`
	Port          yamlInteger  `yaml:"port"`
	SwitchID      *yamlInteger `yaml:"switch_id"`
	Username      *string      `yaml:"username"`
	Password      *string      `yaml:"password"`
	Enabled       bool         `yaml:"enabled"`
}

type yamlInteger int

var errYAMLInteger = errors.New("invalid YAML: port and switch_id must be unquoted decimal integers without leading zeros")

func (v *yamlInteger) UnmarshalYAML(node *yaml.Node) error {
	n, err := strconv.Atoi(node.Value)
	if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!int" || err != nil || strconv.Itoa(n) != node.Value {
		return errYAMLInteger
	}
	*v = yamlInteger(n)
	return nil
}

// decodeConfig parses YAML and resolves TLS paths relative to an
// absolute configuration directory without performing filesystem I/O.
func decodeConfig(data []byte, configDir string) (Config, error) {
	if len(data) > maxYAMLBytes {
		return Config{}, errors.New("YAML configuration exceeds 4 MiB")
	}
	var input struct {
		Bind     string      `yaml:"bind"`
		Defaults Defaults    `yaml:"defaults"`
		Tools    []*yamlTool `yaml:"tools"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&input); err != nil {
		if errors.Is(err, errYAMLInteger) {
			return Config{}, errYAMLInteger
		}
		// Decoder errors can include fragments of credential values.
		return Config{}, errors.New("invalid YAML configuration: check syntax, field names, types and duplicate keys")
	}
	if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
		return Config{}, errors.New("expected exactly one YAML configuration document")
	}
	if input.Tools == nil {
		return Config{}, errors.New("invalid configuration: tools must be a list (use [] for none)")
	}
	cfg := Config{Bind: input.Bind, Defaults: input.Defaults, Tools: make([]Tool, len(input.Tools))}
	for i, tool := range input.Tools {
		if tool == nil || tool.SwitchID == nil || *tool.SwitchID < 0 || int64(*tool.SwitchID) > MaxSwitchID {
			return Config{}, fmt.Errorf("invalid configuration: tools[%d] requires an explicit nonnegative, browser-safe switch_id", i)
		}
		cfg.Tools[i] = Tool{
			InterlockName: tool.InterlockName, IP: tool.IP, Protocol: tool.Protocol,
			Port: int(tool.Port), SwitchID: int(*tool.SwitchID),
			Username: tool.Username, Password: tool.Password, Enabled: tool.Enabled,
		}
	}

	cfg.Defaults.ShellyTLS.ServerCAFile = resolveRelativePath(
		configDir,
		cfg.Defaults.ShellyTLS.ServerCAFile,
	)

	cfg.Defaults.ShellyTLS.ClientCertFile = resolveRelativePath(
		configDir,
		cfg.Defaults.ShellyTLS.ClientCertFile,
	)

	cfg.Defaults.ShellyTLS.ClientKeyFile = resolveRelativePath(
		configDir,
		cfg.Defaults.ShellyTLS.ClientKeyFile,
	)

	return cfg, nil
}

func resolveRelativePath(baseDir string, path string) string {
	path = strings.TrimSpace(path)

	if path == "" || filepath.IsAbs(path) {
		return path
	}

	return filepath.Clean(filepath.Join(baseDir, path))
}

func WriteAtomic(path string, cfg Config) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}

	backupPath := path + ".bak"
	if oldData, err := os.ReadFile(path); err == nil {
		_ = os.WriteFile(backupPath, oldData, 0640)
	}

	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0640); err != nil {
		return err
	}

	return os.Rename(tmpPath, path)
}

func ApplyDefaults(cfg *Config) {
	if cfg.Bind == "" {
		cfg.Bind = "0.0.0.0"
	}

	if cfg.Defaults.TimeoutMS <= 0 {
		cfg.Defaults.TimeoutMS = 3000
	}

	if cfg.Defaults.SafeStateOnError == "" {
		cfg.Defaults.SafeStateOnError = "off"
	}
}

func SafeOutput(cfg Config) bool {
	return strings.EqualFold(cfg.Defaults.SafeStateOnError, "on")
}

// Validate checks all tools, including disabled ones.
func Validate(cfg Config) error {
	return validateConfig(cfg, false)
}

// ValidateEnabledTools checks only enabled tools and their TLS requirements.
func ValidateEnabledTools(cfg Config) error {
	return validateConfig(cfg, true)
}

func validateConfig(cfg Config, enabledOnly bool) error {
	ApplyDefaults(&cfg)

	seenPorts := map[int]string{}
	httpsRequired := false
	for _, tool := range cfg.Tools {
		if enabledOnly && !tool.Enabled {
			continue
		}

		if err := ValidateTool(tool); err != nil {
			return err
		}

		if existing, ok := seenPorts[tool.Port]; ok {
			label := "port"
			if enabledOnly {
				label = "enabled port"
			}
			return fmt.Errorf(
				"duplicate %s %d used by %s and %s",
				label,
				tool.Port,
				existing,
				tool.InterlockName,
			)
		}

		seenPorts[tool.Port] = tool.InterlockName
		httpsRequired = httpsRequired || ToolProtocol(tool) == "https"
	}

	if httpsRequired || cfg.Defaults.ShellyTLS.Configured() {
		return validateTLSConfig(cfg.Defaults.ShellyTLS)
	}
	return nil
}

func ValidateTool(tool Tool) error {
	if strings.TrimSpace(tool.InterlockName) == "" {
		return errors.New("missing interlock_name")
	}

	if tool.Port < MinToolPort || tool.Port > MaxToolPort {
		return fmt.Errorf(
			"tool %q port must be between %d and %d",
			tool.InterlockName,
			MinToolPort,
			MaxToolPort,
		)
	}

	if strings.TrimSpace(tool.IP) == "" {
		return errors.New("missing ip")
	}

	if strings.Contains(tool.IP, "://") {
		return fmt.Errorf(
			"tool %q ip must not include a URL scheme",
			tool.InterlockName,
		)
	}

	if tool.SwitchID < 0 {
		return fmt.Errorf("invalid switch_id %d", tool.SwitchID)
	}

	return validateToolProtocol(tool)
}

// ToolProtocol returns the normalized RPC protocol for a tool. An omitted
// protocol remains backward-compatible with existing configurations and uses
// plain HTTP.
func ToolProtocol(tool Tool) string {
	protocol := strings.ToLower(strings.TrimSpace(tool.Protocol))
	if protocol == "" {
		return "http"
	}

	return protocol
}

func validateToolProtocol(tool Tool) error {
	switch ToolProtocol(tool) {
	case "http", "https":
		return nil
	default:
		return fmt.Errorf(
			"tool %q has invalid protocol %q; expected http or https",
			tool.InterlockName,
			tool.Protocol,
		)
	}
}

// Configured also covers partial configurations. The Shelly transport loads
// TLS material at startup even when every current tool uses plain HTTP.
func (c ShellyTLSConfig) Configured() bool {
	return strings.TrimSpace(c.ServerCAFile) != "" ||
		strings.TrimSpace(c.ClientCertFile) != "" ||
		strings.TrimSpace(c.ClientKeyFile) != ""
}

func validateTLSConfig(tlsConfig ShellyTLSConfig) error {
	if strings.TrimSpace(tlsConfig.ServerCAFile) == "" {
		return errors.New("defaults.shelly_tls.server_ca_file is required when HTTPS is enabled or TLS files are configured")
	}

	if strings.TrimSpace(tlsConfig.ClientCertFile) == "" {
		return errors.New("defaults.shelly_tls.client_cert_file is required when HTTPS is enabled or TLS files are configured")
	}

	if strings.TrimSpace(tlsConfig.ClientKeyFile) == "" {
		return errors.New("defaults.shelly_tls.client_key_file is required when HTTPS is enabled or TLS files are configured")
	}

	return nil
}
