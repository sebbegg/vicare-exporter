// Package config reads the exporter's VICARE_* environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/monotek/vicare-exporter/internal/vicare"
)

// Config holds the exporter's settings.
type Config struct {
	ClientID  string
	Username  string
	Password  string
	TokenFile string

	MetricsPort  int
	PollInterval time.Duration
	LogLevel     slog.Level

	IgnoreDeviceIDs []string
	// the API doesn't provide the names set in the ViCare app
	DeviceNames map[string]string
	RoomNames   map[string]string

	// settings that have no effect anymore, to log at start
	Warnings []string
}

// Load reads the configuration through lookup, which is os.LookupEnv outside of tests.
func Load(lookup func(string) (string, bool)) (Config, error) {
	get := func(key, def string) string {
		if v, ok := lookup(key); ok && v != "" {
			return v
		}
		return def
	}

	cfg := Config{
		ClientID:  get("VICARE_CLIENT_ID", ""),
		Username:  get("VICARE_USERNAME", ""),
		Password:  get("VICARE_PASSWORD", ""),
		TokenFile: ".vicare_token",
	}
	// set but empty keeps the token only in memory
	if tokenFile, ok := lookup("VICARE_TOKEN_FILE"); ok {
		cfg.TokenFile = strings.TrimSpace(tokenFile)
	}
	if _, ok := lookup("VICARE_METRIC_PREFIX"); ok {
		cfg.Warnings = append(cfg.Warnings,
			"VICARE_METRIC_PREFIX has no effect anymore: all metrics start with vicare_, remove it")
	}

	var errs []error
	for _, v := range []struct{ key, value string }{
		{"VICARE_CLIENT_ID", cfg.ClientID},
		{"VICARE_USERNAME", cfg.Username},
		{"VICARE_PASSWORD", cfg.Password},
	} {
		if v.value == "" {
			errs = append(errs, fmt.Errorf("%s is required", v.key))
		}
	}

	port, err := strconv.Atoi(strings.TrimSpace(get("VICARE_METRICS_PORT", "9100")))
	if err != nil || port < 0 || port > 65535 {
		errs = append(errs, fmt.Errorf("VICARE_METRICS_PORT must be a port number, got %q", get("VICARE_METRICS_PORT", "")))
	}
	cfg.MetricsPort = port

	interval, err := strconv.Atoi(strings.TrimSpace(get("VICARE_POLL_INTERVAL", "120")))
	if err != nil {
		errs = append(errs, fmt.Errorf("VICARE_POLL_INTERVAL must be a number of seconds, got %q", get("VICARE_POLL_INTERVAL", "")))
	}
	// 0 or less fetches on every scrape
	cfg.PollInterval = time.Duration(max(interval, 0)) * time.Second

	cfg.LogLevel, err = parseLevel(get("VICARE_LOGLEVEL", "INFO"))
	if err != nil {
		errs = append(errs, err)
	}

	// set but empty means: ignore no device, not even the gateway
	ignore, ok := lookup("VICARE_IGNORE_DEVICE_IDS")
	if !ok {
		ignore = vicare.GatewayDeviceID
	}
	for id := range strings.SplitSeq(ignore, ",") {
		if id = strings.TrimSpace(id); id != "" {
			cfg.IgnoreDeviceIDs = append(cfg.IgnoreDeviceIDs, id)
		}
	}

	if cfg.DeviceNames, err = ParseNameMapping(get("VICARE_DEVICE_NAMES", "")); err != nil {
		errs = append(errs, fmt.Errorf("VICARE_DEVICE_NAMES: %w", err))
	}
	if cfg.RoomNames, err = ParseNameMapping(get("VICARE_ROOM_NAMES", "")); err != nil {
		errs = append(errs, fmt.Errorf("VICARE_ROOM_NAMES: %w", err))
	}

	return cfg, errors.Join(errs...)
}

// parseLevel accepts the Python log level names the exporter used before.
func parseLevel(value string) (slog.Level, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "DEBUG":
		return slog.LevelDebug, nil
	// NOTSET: the Python logger inherited INFO from the root logger
	case "INFO", "NOTSET":
		return slog.LevelInfo, nil
	case "WARNING", "WARN":
		return slog.LevelWarn, nil
	case "ERROR", "CRITICAL", "FATAL":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("VICARE_LOGLEVEL must be DEBUG, INFO, WARNING or ERROR, got %q", value)
}

// ParseNameMapping parses "ID=Name,ID=Name", e.g. for room or device names.
func ParseNameMapping(value string) (map[string]string, error) {
	mapping := map[string]string{}
	for entry := range strings.SplitSeq(value, ",") {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		key, name, found := strings.Cut(entry, "=")
		key, name = strings.TrimSpace(key), strings.TrimSpace(name)
		if !found || key == "" || name == "" {
			return nil, fmt.Errorf("invalid name mapping entry %q, use ID=Name", strings.TrimSpace(entry))
		}
		mapping[key] = name
	}
	return mapping, nil
}
