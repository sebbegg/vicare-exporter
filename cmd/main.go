// Command vicare-exporter exports the features of Viessmann ViCare devices as
// Prometheus metrics.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/monotek/vicare-exporter/internal/collector"
	"github.com/monotek/vicare-exporter/internal/config"
	"github.com/monotek/vicare-exporter/internal/vicare"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "vicare-exporter:", err)
		os.Exit(1)
	}
}

func run() error {
	// .env from the working directory or a parent
	dotenv, invalidLines, err := config.LoadDotEnv()
	if err != nil {
		return fmt.Errorf("loading %s: %w", dotenv, err)
	}
	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		return err
	}

	logHandler := slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel})
	logger := slog.New(logHandler)
	slog.SetDefault(logger)
	for _, warning := range cfg.Warnings {
		logger.Warn(warning)
	}
	for _, line := range invalidLines {
		logger.Warn("Skipped a statement in the .env file it couldn't parse", "file", dotenv, "line", line)
	}

	client := vicare.NewClient(vicare.Options{
		ClientID:  cfg.ClientID,
		Username:  cfg.Username,
		Password:  cfg.Password,
		TokenFile: cfg.TokenFile,
		Logger:    logger,
	})
	vicareCollector := collector.New(client, collector.Options{
		IgnoreDeviceIDs: cfg.IgnoreDeviceIDs,
		PollInterval:    cfg.PollInterval,
		DeviceNames:     cfg.DeviceNames,
		RoomNames:       cfg.RoomNames,
		Logger:          logger,
	})

	registry := prometheus.NewRegistry()
	registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		vicareCollector,
	)
	server := &http.Server{
		Handler:           newHandler(registry, logHandler),
		ReadHeaderTimeout: 5 * time.Second,
		// a scrape may wait for a login and a call per gateway
		WriteTimeout: 2 * time.Minute,
		IdleTimeout:  2 * time.Minute,
	}

	listener, err := net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(cfg.MetricsPort)))
	if err != nil {
		return err
	}
	logger.Info(fmt.Sprintf("Start serving metrics on port %d", cfg.MetricsPort))
	logger.Info(fmt.Sprintf("Polling vicare features for user %s every %d seconds", cfg.Username, int(cfg.PollInterval.Seconds())))
	logger.Info(fmt.Sprintf("Using client id %s***", cfg.ClientID[:min(8, len(cfg.ClientID))]))
	if len(cfg.IgnoreDeviceIDs) > 0 {
		logger.Info(fmt.Sprintf("Ignoring device ids: %v", cfg.IgnoreDeviceIDs))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()

	// log in right away instead of on the first scrape; a failure is logged,
	// exported as vicare_up 0 and retried after the poll interval
	vicareCollector.Refresh(ctx)

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
		logger.Info("Received stop signal.")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// newHandler serves the metrics on every path, like the Python exporter did. It
// negotiates the format and the escaping of metric names with the scraper: units
// like liter/hour stay in UTF-8 names for scrapers that accept them, e.g.
// Prometheus 3, and become liter_hour for the others.
func newHandler(gatherer prometheus.Gatherer, logHandler slog.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", promhttp.HandlerFor(gatherer, promhttp.HandlerOpts{
		ErrorLog:          slog.NewLogLogger(logHandler, slog.LevelError),
		ErrorHandling:     promhttp.ContinueOnError,
		EnableOpenMetrics: true,
	}))
	return mux
}
