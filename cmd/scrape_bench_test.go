package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"

	"github.com/monotek/vicare-exporter/internal/collector"
	"github.com/monotek/vicare-exporter/internal/vicare"
)

// boilers serves the test boiler as several devices, about as many series as a
// real installation with thermostats.
type boilers struct {
	count    int
	features []vicare.Feature
}

func (b boilers) Devices(context.Context) ([]vicare.Device, error) {
	devices := make([]vicare.Device, b.count)
	for i := range devices {
		devices[i] = vicare.Device{InstallationID: "1", GatewaySerial: "serial", ID: strconv.Itoa(i)}
	}
	return devices, nil
}

func (b boilers) GatewayFeatures(context.Context, string, string) ([]vicare.Feature, error) {
	var all []vicare.Feature
	for i := range b.count {
		for _, f := range b.features {
			f.DeviceID = strconv.Itoa(i)
			all = append(all, f)
		}
	}
	return all, nil
}

// BenchmarkScrape measures a scrape served from the cache, as Prometheus 3 asks
// for it, with and without compression.
func BenchmarkScrape(b *testing.B) {
	raw, err := os.ReadFile("../internal/collector/testdata/0_ANng_data.json")
	if err != nil {
		b.Fatal(err)
	}
	var data map[string]struct {
		Data []vicare.Feature `json:"data"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		b.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	vicareCollector := collector.New(boilers{count: 5, features: data["1"].Data}, collector.Options{
		PollInterval: time.Hour,
		Logger:       logger,
	})
	registry := prometheus.NewRegistry()
	registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		vicareCollector,
	)
	vicareCollector.Refresh(b.Context())
	handler := newHandler(registry, logger.Handler())

	for name, encoding := range map[string]string{"plain": "", "gzip": "gzip"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
				req.Header.Set("Accept", "text/plain;version=1.0.0;escaping=allow-utf-8")
				if encoding != "" {
					req.Header.Set("Accept-Encoding", encoding)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					b.Fatalf("status %d", rec.Code)
				}
			}
		})
	}
}
