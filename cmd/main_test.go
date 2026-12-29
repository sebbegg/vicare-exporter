package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/monotek/vicare-exporter/internal/collector"
	"github.com/monotek/vicare-exporter/internal/vicare"
)

type flowAPI struct{}

func (flowAPI) Devices(context.Context) ([]vicare.Device, error) {
	return []vicare.Device{{InstallationID: "1", GatewaySerial: "g", ID: "0"}}, nil
}

func (flowAPI) GatewayFeatures(context.Context, string, string) ([]vicare.Feature, error) {
	return []vicare.Feature{{
		Feature: "heating.flow", GatewayID: "g", DeviceID: "0",
		Properties: map[string]vicare.Property{"value": {Value: 300.0, Unit: "liter/hour"}},
	}}, nil
}

// The metric names follow the format the scraper asks for, as with the Python
// exporter: units like liter/hour stay in UTF-8 names when it accepts them.
func TestMetricNamesFollowTheNegotiatedEscaping(t *testing.T) {
	tests := map[string]struct {
		accept string
		want   []string
	}{
		"no Accept header": {"", []string{`vicare_heating_flow_value_liter_hour{device_id="0",gateway_id="g",installation_id="1"} 300`}},
		"Prometheus 2":     {"text/plain;version=0.0.4;q=0.5", []string{`vicare_heating_flow_value_liter_hour{`}},
		"Prometheus 3": {
			"application/openmetrics-text;version=1.0.0;escaping=allow-utf-8;q=0.6,application/openmetrics-text;version=0.0.1;q=0.5,text/plain;version=1.0.0;escaping=allow-utf-8;q=0.4,text/plain;version=0.0.4;q=0.3,*/*;q=0.2",
			[]string{`{"vicare_heating_flow_value_liter/hour",device_id="0",gateway_id="g",installation_id="1"} 300`, "# EOF"},
		},
		"text with UTF-8": {"text/plain;version=1.0.0;escaping=allow-utf-8", []string{`{"vicare_heating_flow_value_liter/hour",`}},
	}
	registry := prometheus.NewRegistry()
	registry.MustRegister(collector.New(flowAPI{}, collector.Options{Logger: slog.New(slog.DiscardHandler)}))
	srv := httptest.NewServer(newHandler(registry, slog.New(slog.DiscardHandler).Handler()))
	t.Cleanup(srv.Close)

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/metrics", nil)
			if err != nil {
				t.Fatal(err)
			}
			if tt.accept != "" {
				req.Header.Set("Accept", tt.accept)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}

			for _, want := range tt.want {
				if !strings.Contains(string(body), want) {
					t.Errorf("answer (%s) has no %s:\n%s", resp.Header.Get("Content-Type"), want, body)
				}
			}
		})
	}
}
