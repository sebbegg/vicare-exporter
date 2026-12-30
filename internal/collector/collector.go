// Package collector turns the features of ViCare devices into Prometheus metrics.
package collector

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/monotek/vicare-exporter/internal/vicare"
)

// metricPrefix starts every feature metric, like vicare_up and vicare_device_up,
// so all metrics are easy to find, e.g. in Grafana Explore.
const metricPrefix = "vicare_"

var units = map[string]string{"kilowattHour": "kWh"}

// propertyNames are the feature properties exported as metrics.
var propertyNames = []string{
	"active", "currentDay", "day", "week", "month", "year", "hours", "level", "position",
	"shift", "slope", "starts", "status", "temperature", "value",
}

// aggregations are the properties whose value is a list of periods, newest first.
var aggregations = []string{"day", "week", "month", "year"}

var upDesc = prometheus.NewDesc("vicare_up",
	"1 if the last login and fetch from the ViCare API succeeded, else 0", nil, nil)

const deviceUpHelp = "1 if the last fetch of the device's features succeeded, else 0"

// API is the part of the ViCare API the collector uses.
type API interface {
	// Devices logs in if needed and lists the devices.
	Devices(ctx context.Context) ([]vicare.Device, error)
	// GatewayFeatures returns the features of all devices of a gateway.
	GatewayFeatures(ctx context.Context, installationID, gatewaySerial string) ([]vicare.Feature, error)
}

// Options configure a Collector.
type Options struct {
	IgnoreDeviceIDs []string
	// minimum time between two fetches; scrapes in between get the cached values
	PollInterval time.Duration
	DeviceNames  map[string]string
	RoomNames    map[string]string
	Logger       *slog.Logger
	Now          func() time.Time
}

// Collector is a prometheus.Collector for the features of all ViCare devices.
type Collector struct {
	api    API
	opts   Options
	logger *slog.Logger

	// mu serializes fetches, so parallel scrapes share one
	mu sync.Mutex
	// nil until the next login
	devices   []vicare.Device
	fetched   bool
	lastFetch time.Time
	// the metrics of the last fetch, built once and sent on every scrape until the next
	metrics []prometheus.Metric
}

// result is what one fetch returned.
type result struct {
	up       bool
	devices  []deviceStatus
	features []installationFeatures
}

type deviceStatus struct {
	device vicare.Device
	up     bool
}

type installationFeatures struct {
	installationID string
	features       []vicare.Feature
}

// New returns a collector that fetches the features from api.
func New(api API, opts Options) *Collector {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Collector{api: api, opts: opts, logger: opts.Logger}
}

// Describe sends nothing: the metrics depend on the devices, so the collector is
// unchecked. It also keeps registering from logging in.
func (c *Collector) Describe(chan<- *prometheus.Desc) {}

// Collect fetches the features, unless the last fetch is more recent than the
// poll interval, and sends them as metrics.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	// promhttp passes no context: the client's timeouts bound the fetch
	for _, m := range c.refresh(context.Background()) {
		ch <- m
	}
}

// buildMetrics turns the result of a fetch into metrics.
func (c *Collector) buildMetrics(r result) []prometheus.Metric {
	metrics := []prometheus.Metric{prometheus.MustNewConstMetric(upDesc, prometheus.GaugeValue, boolValue(r.up))}
	add := func(name, help string, labels map[string]string, value float64) {
		if m, ok := c.constMetric(name, help, labels, value); ok {
			metrics = append(metrics, m)
		}
	}
	for _, s := range r.devices {
		labels := c.deviceLabels(s.device.InstallationID, s.device.GatewaySerial, s.device.ID)
		add("vicare_device_up", deviceUpHelp, labels, boolValue(s.up))
	}
	for _, installation := range r.features {
		for _, f := range installation.features {
			for _, m := range c.featureMetrics(installation.installationID, f) {
				add(m.name, m.help, m.labels, m.value)
			}
		}
	}
	return metrics
}

func (c *Collector) constMetric(name, help string, labels map[string]string, value float64) (prometheus.Metric, bool) {
	names := make([]string, 0, len(labels))
	for name := range labels {
		names = append(names, name)
	}
	slices.Sort(names)
	values := make([]string, len(names))
	for i, name := range names {
		values[i] = labels[name]
	}
	metric, err := prometheus.NewConstMetric(prometheus.NewDesc(name, help, names, nil), prometheus.GaugeValue, value, values...)
	if err != nil {
		c.logger.Debug("Skipping metric", "name", name, "err", err)
		return nil, false
	}
	return metric, true
}

// Refresh fetches the features unless the last fetch is more recent than the
// poll interval. Scrapes do it on their own; call it to log in at start.
func (c *Collector) Refresh(ctx context.Context) {
	c.refresh(ctx)
}

// refresh is Refresh, returning the metrics of the last fetch.
func (c *Collector) refresh(ctx context.Context) []prometheus.Metric {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.opts.Now()
	if c.fetched && now.Sub(c.lastFetch) <= c.opts.PollInterval {
		c.logger.Debug("Serving metrics cached at " + c.lastFetch.Format(time.DateTime))
		return c.metrics
	}

	c.logger.Info("Fetching metrics")
	// also on failure: retry only after the interval, so a wrong password
	// doesn't hit the login on every scrape
	c.fetched, c.lastFetch = true, now
	r, err := c.fetch(ctx)
	switch {
	case err != nil:
		c.logger.Error("Fetching metrics failed", "err", err)
		r = result{}
	case !r.up:
		c.logger.Error("Fetching metrics failed: no device answered")
	}
	if !r.up {
		// log in again on the next attempt, e.g. after a revoked token
		c.devices = nil
	}
	c.metrics = c.buildMetrics(r)
	return c.metrics
}

func (c *Collector) fetch(ctx context.Context) (result, error) {
	if c.devices == nil {
		devices, err := c.api.Devices(ctx)
		if err != nil {
			return result{}, err
		}
		c.devices = devices
	}

	var r result
	// all devices of a gateway come with one call
	for _, gateway := range c.gateways() {
		first := gateway[0]
		features, err := c.api.GatewayFeatures(ctx, first.InstallationID, first.GatewaySerial)
		if err != nil {
			// one broken gateway must not hide the others
			c.logger.Error("Fetching device "+deviceIDs(gateway)+" failed", "err", err)
			for _, d := range gateway {
				r.devices = append(r.devices, deviceStatus{device: d})
			}
			continue
		}

		// keep the requested devices, and report devices the answer has no features for as down
		var kept []vicare.Feature
		answered := map[string]bool{}
		for _, f := range features {
			id := f.Device()
			if slices.ContainsFunc(gateway, func(d vicare.Device) bool { return d.ID == id }) {
				answered[id] = true
				kept = append(kept, f)
			}
		}
		for _, d := range gateway {
			r.devices = append(r.devices, deviceStatus{device: d, up: answered[d.ID]})
		}
		r.addFeatures(first.InstallationID, kept)
	}

	r.up = len(r.devices) == 0 || slices.ContainsFunc(r.devices, func(s deviceStatus) bool { return s.up })
	return r, nil
}

// addFeatures merges the features of all gateways of an installation.
func (r *result) addFeatures(installationID string, features []vicare.Feature) {
	for i := range r.features {
		if r.features[i].installationID == installationID {
			r.features[i].features = append(r.features[i].features, features...)
			return
		}
	}
	r.features = append(r.features, installationFeatures{installationID, features})
}

// gateways groups the devices that aren't ignored by gateway, in the order of the API.
func (c *Collector) gateways() [][]vicare.Device {
	var gateways [][]vicare.Device
	index := map[[2]string]int{}
	for _, d := range c.devices {
		if slices.Contains(c.opts.IgnoreDeviceIDs, d.ID) {
			continue
		}
		key := [2]string{d.InstallationID, d.GatewaySerial}
		i, ok := index[key]
		if !ok {
			i = len(gateways)
			index[key] = i
			gateways = append(gateways, nil)
		}
		gateways[i] = append(gateways[i], d)
	}
	return gateways
}

func deviceIDs(devices []vicare.Device) string {
	ids := make([]string, len(devices))
	for i, d := range devices {
		ids[i] = d.ID
	}
	return strings.Join(ids, ", ")
}

func (c *Collector) deviceLabels(installationID, gatewayID, deviceID string) map[string]string {
	labels := map[string]string{
		"installation_id": installationID,
		"gateway_id":      gatewayID,
		"device_id":       deviceID,
	}
	if name := c.opts.DeviceNames[deviceID]; name != "" {
		labels["device_name"] = name
	}
	return labels
}

type metric struct {
	name, help string
	labels     map[string]string
	value      float64
}

// featureMetrics returns one metric per exported property of the feature.
func (c *Collector) featureMetrics(installationID string, f vicare.Feature) []metric {
	// a heating circuit, burner or other numbered component becomes a label
	componentID, componentLabel, baseName := splitComponent(f.Feature)

	var metrics []metric
	for _, property := range propertyNames {
		prop, ok := f.Properties[property]
		if !ok {
			continue
		}

		labels := c.deviceLabels(installationID, f.GatewayID, f.Device())
		if componentLabel != "" {
			labels[componentLabel] = componentID
		}
		if componentLabel == "rooms_id" {
			if name := c.opts.RoomNames[componentID]; name != "" {
				labels["room_name"] = name
			}
		}

		var value float64
		ok = true
		switch v := prop.Value.(type) {
		case float64:
			value = v
		case bool:
			value = boolValue(v)
		case string:
			labels["value"] = v
			value = 1
		case []any:
			// only the current aggregation window
			value, ok = currentPeriod(property, v)
		default:
			ok = false
		}
		if !ok {
			c.logger.Debug("Skipping property", "feature", f.Feature, "property", property, "value", prop.Value)
			continue
		}

		name := metricPrefix + baseName + "_" + property
		// the name without the unit, as the Python exporter had it
		help := name
		unit := prop.Unit
		if u, ok := units[unit]; ok {
			unit = u
		}
		if unit != "" && !strings.HasSuffix(name, "_"+unit) {
			name += "_" + unit
		}
		metrics = append(metrics, metric{name: name, help: help, labels: labels, value: value})
	}
	return metrics
}

func currentPeriod(property string, periods []any) (float64, bool) {
	if !slices.Contains(aggregations, property) {
		return 0, false
	}
	if len(periods) == 0 {
		return 0, true
	}
	v, ok := periods[0].(float64)
	return v, ok
}

// splitComponent removes the first numeric part of a feature name and returns it
// with a label named after the part before it, e.g. heating.burners.0.modulation
// becomes "0", "burners_id" and heating_burners_modulation.
func splitComponent(feature string) (id, label, name string) {
	parts := strings.Split(feature, ".")
	for i := 1; i < len(parts); i++ {
		if isDigits(parts[i]) {
			rest := slices.Concat(parts[:i], parts[i+1:])
			return parts[i], parts[i-1] + "_id", strings.Join(rest, "_")
		}
	}
	return "", "", strings.Join(parts, "_")
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

func boolValue(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
