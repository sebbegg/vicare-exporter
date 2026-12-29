package config

import (
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func lookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func required() map[string]string {
	return map[string]string{
		"VICARE_CLIENT_ID": "client",
		"VICARE_USERNAME":  "user@example.com",
		"VICARE_PASSWORD":  "secret",
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(lookup(required()))
	if err != nil {
		t.Fatal(err)
	}

	if cfg.ClientID != "client" || cfg.Username != "user@example.com" || cfg.Password != "secret" {
		t.Errorf("credentials = %q %q %q", cfg.ClientID, cfg.Username, cfg.Password)
	}
	if cfg.TokenFile != ".vicare_token" {
		t.Errorf("TokenFile = %q, want .vicare_token", cfg.TokenFile)
	}
	if cfg.MetricsPort != 9100 {
		t.Errorf("MetricsPort = %d, want 9100", cfg.MetricsPort)
	}
	if cfg.PollInterval != 120*time.Second {
		t.Errorf("PollInterval = %v, want 2m", cfg.PollInterval)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want INFO", cfg.LogLevel)
	}
	if !slices.Equal(cfg.IgnoreDeviceIDs, []string{"gateway"}) {
		t.Errorf("IgnoreDeviceIDs = %q, want [gateway]", cfg.IgnoreDeviceIDs)
	}
	if len(cfg.DeviceNames) != 0 || len(cfg.RoomNames) != 0 {
		t.Errorf("names = %v %v, want none", cfg.DeviceNames, cfg.RoomNames)
	}
	if len(cfg.Warnings) != 0 {
		t.Errorf("Warnings = %q, want none", cfg.Warnings)
	}
}

func TestLoadAllVariables(t *testing.T) {
	env := required()
	env["VICARE_TOKEN_FILE"] = "/data/token"
	env["VICARE_METRICS_PORT"] = "9200"
	env["VICARE_POLL_INTERVAL"] = " 300 "
	env["VICARE_LOGLEVEL"] = "DEBUG"
	env["VICARE_IGNORE_DEVICE_IDS"] = "gateway,0"
	env["VICARE_DEVICE_NAMES"] = "zigbee-1=Kitchen radiator"
	env["VICARE_ROOM_NAMES"] = "1=Bedroom,9=Bathroom"

	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}

	if cfg.TokenFile != "/data/token" || cfg.MetricsPort != 9200 || cfg.PollInterval != 300*time.Second {
		t.Errorf("TokenFile, MetricsPort, PollInterval = %q %d %v", cfg.TokenFile, cfg.MetricsPort, cfg.PollInterval)
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v, want DEBUG", cfg.LogLevel)
	}
	if !slices.Equal(cfg.IgnoreDeviceIDs, []string{"gateway", "0"}) {
		t.Errorf("IgnoreDeviceIDs = %q", cfg.IgnoreDeviceIDs)
	}
	if !maps.Equal(cfg.DeviceNames, map[string]string{"zigbee-1": "Kitchen radiator"}) {
		t.Errorf("DeviceNames = %v", cfg.DeviceNames)
	}
	if !maps.Equal(cfg.RoomNames, map[string]string{"1": "Bedroom", "9": "Bathroom"}) {
		t.Errorf("RoomNames = %v", cfg.RoomNames)
	}
}

// as in the Python exporter, where a negative interval fetched on every scrape
func TestNegativeIntervalFetchesOnEveryScrape(t *testing.T) {
	env := required()
	env["VICARE_POLL_INTERVAL"] = "-1"

	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}

	if cfg.PollInterval != 0 {
		t.Errorf("PollInterval = %v, want 0", cfg.PollInterval)
	}
}

// The prefix isn't configurable anymore: all metrics start with vicare_.
func TestMetricPrefixVariableOnlyWarns(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		t.Run(value, func(t *testing.T) {
			env := required()
			env["VICARE_METRIC_PREFIX"] = value

			cfg, err := Load(lookup(env))
			if err != nil {
				t.Fatal(err)
			}

			if len(cfg.Warnings) != 1 || !strings.Contains(cfg.Warnings[0], "VICARE_METRIC_PREFIX") {
				t.Errorf("Warnings = %q, want one about VICARE_METRIC_PREFIX", cfg.Warnings)
			}
		})
	}
}

func TestEmptyTokenFileKeepsTheTokenInMemory(t *testing.T) {
	env := required()
	env["VICARE_TOKEN_FILE"] = ""

	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}

	if cfg.TokenFile != "" {
		t.Errorf("TokenFile = %q, want none", cfg.TokenFile)
	}
}

func TestEmptyIgnoreListExportsTheGateway(t *testing.T) {
	env := required()
	env["VICARE_IGNORE_DEVICE_IDS"] = ""

	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}

	if slices.Contains(cfg.IgnoreDeviceIDs, "gateway") {
		t.Errorf("IgnoreDeviceIDs = %q, want gateway not ignored", cfg.IgnoreDeviceIDs)
	}
}

func TestLogLevels(t *testing.T) {
	tests := map[string]slog.Level{
		"DEBUG":    slog.LevelDebug,
		"info":     slog.LevelInfo,
		"WARNING":  slog.LevelWarn,
		"WARN":     slog.LevelWarn,
		"ERROR":    slog.LevelError,
		"CRITICAL": slog.LevelError,
		// the Python logger inherited INFO from the root logger
		"NOTSET": slog.LevelInfo,
	}
	for value, want := range tests {
		t.Run(value, func(t *testing.T) {
			env := required()
			env["VICARE_LOGLEVEL"] = value

			cfg, err := Load(lookup(env))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.LogLevel != want {
				t.Errorf("LogLevel = %v, want %v", cfg.LogLevel, want)
			}
		})
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name, key, value, wantErr string
	}{
		{"missing client id", "VICARE_CLIENT_ID", "", "VICARE_CLIENT_ID"},
		{"missing username", "VICARE_USERNAME", "", "VICARE_USERNAME"},
		{"missing password", "VICARE_PASSWORD", "", "VICARE_PASSWORD"},
		{"port not a number", "VICARE_METRICS_PORT", "abc", "VICARE_METRICS_PORT"},
		{"port out of range", "VICARE_METRICS_PORT", "70000", "VICARE_METRICS_PORT"},
		{"interval not a number", "VICARE_POLL_INTERVAL", "5m", "VICARE_POLL_INTERVAL"},
		{"unknown log level", "VICARE_LOGLEVEL", "VERBOSE", "VICARE_LOGLEVEL"},
		{"device name without id", "VICARE_DEVICE_NAMES", "=Kitchen", "ID=Name"},
		{"room name without name", "VICARE_ROOM_NAMES", "1=", "ID=Name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := required()
			if tt.value == "" {
				delete(env, tt.key)
			} else {
				env[tt.key] = tt.value
			}

			_, err := Load(lookup(env))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Load() error = %v, want one naming %s", err, tt.wantErr)
			}
		})
	}
}

func TestParseNameMapping(t *testing.T) {
	tests := []struct {
		value string
		want  map[string]string
	}{
		{"", map[string]string{}},
		{"0=Living room", map[string]string{"0": "Living room"}},
		{" 1 = Bedroom , zigbee-1=Kitchen radiator,, ", map[string]string{"1": "Bedroom", "zigbee-1": "Kitchen radiator"}},
		{"RoomControl-1=Raum=Steuerung", map[string]string{"RoomControl-1": "Raum=Steuerung"}},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			got, err := ParseNameMapping(tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(got, tt.want) {
				t.Errorf("ParseNameMapping(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestParseNameMappingRejectsInvalidEntries(t *testing.T) {
	for _, value := range []string{"Living room", "=Living room", "1="} {
		t.Run(value, func(t *testing.T) {
			if _, err := ParseNameMapping(value); err == nil || !strings.Contains(err.Error(), "ID=Name") {
				t.Fatalf("ParseNameMapping(%q) error = %v, want one naming ID=Name", value, err)
			}
		})
	}
}
