package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	"github.com/monotek/vicare-exporter/internal/vicare"
)

// fakeAPI serves features per gateway, keyed "installation/serial".
type fakeAPI struct {
	devices  []vicare.Device
	features map[string]func() ([]vicare.Feature, error)
	// errors of the next logins, nil for success
	loginErrs []error
	logins    int
	calls     map[string]int
}

func (f *fakeAPI) Devices(context.Context) ([]vicare.Device, error) {
	f.logins++
	if len(f.loginErrs) > 0 {
		err := f.loginErrs[0]
		f.loginErrs = f.loginErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	return f.devices, nil
}

func (f *fakeAPI) GatewayFeatures(_ context.Context, installationID, serial string) ([]vicare.Feature, error) {
	key := installationID + "/" + serial
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[key]++
	features, ok := f.features[key]
	if !ok {
		return nil, fmt.Errorf("unexpected call for gateway %s", key)
	}
	return features()
}

func devices(installationID, serial string, ids ...string) []vicare.Device {
	var ds []vicare.Device
	for _, id := range ids {
		ds = append(ds, vicare.Device{InstallationID: installationID, GatewaySerial: serial, ID: id})
	}
	return ds
}

func answer(features ...vicare.Feature) func() ([]vicare.Feature, error) {
	return func() ([]vicare.Feature, error) { return features, nil }
}

func failure(err error) func() ([]vicare.Feature, error) {
	return func() ([]vicare.Feature, error) { return nil, err }
}

func feature(name, deviceID string, properties map[string]vicare.Property) vicare.Feature {
	return vicare.Feature{Feature: name, GatewayID: "serial", DeviceID: deviceID, Properties: properties}
}

func value(v any, unit string) map[string]vicare.Property {
	return map[string]vicare.Property{"value": {Value: v, Unit: unit}}
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time          { return c.now }
func (c *clock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func newCollector(t *testing.T, api API, opts Options) (*Collector, *prometheus.Registry) {
	t.Helper()
	opts.Logger = slog.New(slog.DiscardHandler)
	if opts.PollInterval == 0 {
		// one fetch per test, however often it gathers
		opts.PollInterval = time.Hour
	}
	c := New(api, opts)
	reg := prometheus.NewRegistry()
	reg.MustRegister(c)
	return c, reg
}

func gather(t *testing.T, reg prometheus.Gatherer) map[string]*dto.MetricFamily {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather() error = %v", err)
	}
	byName := map[string]*dto.MetricFamily{}
	for _, f := range families {
		byName[f.GetName()] = f
	}
	return byName
}

// sample returns the value of the sample with exactly these labels.
func sample(t *testing.T, reg prometheus.Gatherer, name string, labels map[string]string) (float64, bool) {
	t.Helper()
	family, ok := gather(t, reg)[name]
	if !ok {
		return 0, false
	}
	for _, m := range family.GetMetric() {
		got := map[string]string{}
		for _, l := range m.GetLabel() {
			got[l.GetName()] = l.GetValue()
		}
		if maps.Equal(got, labels) {
			return m.GetGauge().GetValue(), true
		}
	}
	return 0, false
}

func wantSample(t *testing.T, reg prometheus.Gatherer, name string, labels map[string]string, want float64) {
	t.Helper()
	got, ok := sample(t, reg, name, labels)
	if !ok {
		t.Fatalf("no sample %s%v", name, labels)
	}
	if got != want {
		t.Errorf("%s%v = %v, want %v", name, labels, got, want)
	}
}

func up(t *testing.T, reg prometheus.Gatherer) float64 {
	t.Helper()
	v, ok := sample(t, reg, "vicare_up", map[string]string{})
	if !ok {
		t.Fatal("no vicare_up")
	}
	return v
}

func gatewayLabels(deviceID string) map[string]string {
	return map[string]string{"installation_id": "123", "gateway_id": "serial", "device_id": deviceID}
}

// testDataAPI serves a test data file, as written by the Python exporter's
// get_test_data.py: features per installation ID.
func testDataAPI(t *testing.T, path string) *fakeAPI {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]struct {
		Data []vicare.Feature `json:"data"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{features: map[string]func() ([]vicare.Feature, error){}}
	for installationID, installation := range data {
		serial := installation.Data[0].GatewayID
		var ids []string
		for _, f := range installation.Data {
			if !slices.Contains(ids, f.DeviceID) {
				ids = append(ids, f.DeviceID)
			}
		}
		api.devices = append(api.devices, devices(installationID, serial, ids...)...)
		api.features[installationID+"/"+serial] = answer(installation.Data...)
	}
	return api
}

func parseExposition(t *testing.T, text string) map[string]*dto.MetricFamily {
	t.Helper()
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return families
}

// The metrics of the Go exporter are the ones the Python exporter served for the same data.
func TestMetricsMatchThePythonExporter(t *testing.T) {
	tests := map[string]struct {
		golden string
		prefix bool
	}{
		"without prefix": {"testdata/0_ANng_metrics.prom", false},
		"with prefix":    {"testdata/0_ANng_metrics_prefixed.prom", true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			api := testDataAPI(t, "testdata/0_ANng_data.json")
			_, reg := newCollector(t, api, Options{
				MetricPrefix: tt.prefix,
				DeviceNames:  map[string]string{"0": "Boiler"},
			})
			golden, err := os.ReadFile(tt.golden)
			if err != nil {
				t.Fatal(err)
			}

			got := gather(t, reg)
			// the Python test data was collected without device status
			delete(got, "vicare_device_up")

			want := parseExposition(t, string(golden))
			sortSamples := func(f *dto.MetricFamily) {
				slices.SortFunc(f.Metric, func(a, b *dto.Metric) int {
					return strings.Compare(a.String(), b.String())
				})
			}
			for _, f := range got {
				sortSamples(f)
			}
			for _, f := range want {
				sortSamples(f)
			}
			if diff := cmp.Diff(want, got, cmp.Comparer(func(a, b *dto.MetricFamily) bool {
				return a.String() == b.String()
			})); diff != "" {
				t.Errorf("metrics differ from the Python exporter (-python +go):\n%s", diff)
			}
		})
	}
}

func TestFeatureValues(t *testing.T) {
	api := &fakeAPI{
		devices: devices("123", "serial", "0"),
		features: map[string]func() ([]vicare.Feature, error){"123/serial": answer(
			feature("heating.circuits.1.operating.programs.active", "0", value("normal", "")),
			feature("heating.burners.10.modulation", "0", value(12.5, "percent")),
			feature("heating.burners.0.active", "0", map[string]vicare.Property{"active": {Value: true}}),
			feature("heating.gas.consumption.heating", "0", map[string]vicare.Property{
				"day":   {Value: []any{7.0, 9.0}, Unit: "kilowattHour"},
				"week":  {Value: []any{}, Unit: "kilowattHour"},
				"other": {Value: 1.0},
			}),
			feature("heating.flow", "0", value(300.0, "liter/hour")),
			// not exported: a list outside of the aggregation windows, an object, no value
			feature("heating.schedule", "0", map[string]vicare.Property{
				"value":  {Value: []any{1.0}},
				"status": {Value: map[string]any{"a": 1.0}},
				"shift":  {Value: nil},
			}),
		)},
	}
	_, reg := newCollector(t, api, Options{})
	labels := func(extra ...string) map[string]string {
		l := gatewayLabels("0")
		for i := 0; i < len(extra); i += 2 {
			l[extra[i]] = extra[i+1]
		}
		return l
	}

	wantSample(t, reg, "heating_circuits_operating_programs_active_value", labels("circuits_id", "1", "value", "normal"), 1)
	wantSample(t, reg, "heating_burners_modulation_value_percent", labels("burners_id", "10"), 12.5)
	wantSample(t, reg, "heating_burners_active_active", labels("burners_id", "0"), 1)
	wantSample(t, reg, "heating_gas_consumption_heating_day_kWh", labels(), 7)
	wantSample(t, reg, "heating_gas_consumption_heating_week_kWh", labels(), 0)
	// escaped to liter_hour only by the HTTP handler, for scrapers without UTF-8 support
	wantSample(t, reg, "heating_flow_value_liter/hour", labels(), 300)
	for name := range gather(t, reg) {
		if strings.HasPrefix(name, "heating_schedule") || strings.Contains(name, "other") {
			t.Errorf("unexpected metric %s", name)
		}
	}
}

func TestDevicesWithTheSameFeatureShareOneMetricFamily(t *testing.T) {
	trv := func(id string, temperature float64) vicare.Feature {
		return feature("trv.temperature", id, value(temperature, "celsius"))
	}
	api := &fakeAPI{
		devices:  devices("123", "serial", "zigbee-1", "zigbee-2"),
		features: map[string]func() ([]vicare.Feature, error){"123/serial": answer(trv("zigbee-1", 20.5), trv("zigbee-2", 21))},
	}
	_, reg := newCollector(t, api, Options{})

	family := gather(t, reg)["trv_temperature_value_celsius"]

	if family.GetHelp() != "trv_temperature_value" || len(family.GetMetric()) != 2 {
		t.Fatalf("family = %v, want 2 samples", family)
	}
	wantSample(t, reg, "trv_temperature_value_celsius", gatewayLabels("zigbee-2"), 21)
}

func TestNamesAreAddedAsLabels(t *testing.T) {
	api := &fakeAPI{
		devices: devices("123", "serial", "zigbee-1", "zigbee-2", "RoomControl-1"),
		features: map[string]func() ([]vicare.Feature, error){"123/serial": answer(
			feature("trv.temperature", "zigbee-1", value(20.0, "celsius")),
			feature("trv.temperature", "zigbee-2", value(18.0, "celsius")),
			feature("rooms.1.sensors.temperature", "RoomControl-1", value(17.5, "celsius")),
		)},
	}
	_, reg := newCollector(t, api, Options{
		DeviceNames: map[string]string{"zigbee-1": "Kitchen radiator"},
		RoomNames:   map[string]string{"1": "Bedroom"},
	})

	named := gatewayLabels("zigbee-1")
	named["device_name"] = "Kitchen radiator"
	wantSample(t, reg, "trv_temperature_value_celsius", named, 20)
	wantSample(t, reg, "trv_temperature_value_celsius", gatewayLabels("zigbee-2"), 18)
	room := gatewayLabels("RoomControl-1")
	room["rooms_id"] = "1"
	room["room_name"] = "Bedroom"
	wantSample(t, reg, "rooms_sensors_temperature_value_celsius", room, 17.5)
	wantSample(t, reg, "vicare_device_up", named, 1)
}

func TestFailedLoginKeepsServingAndRetriesAfterTheInterval(t *testing.T) {
	clk := &clock{now: time.Unix(1000, 0)}
	api := &fakeAPI{
		devices:   devices("123", "serial", "0"),
		features:  map[string]func() ([]vicare.Feature, error){"123/serial": answer(feature("heating.boiler", "0", nil))},
		loginErrs: []error{errors.New("invalid credentials")},
	}
	_, reg := newCollector(t, api, Options{PollInterval: time.Minute, Now: clk.Now})

	if up(t, reg) != 0 {
		t.Error("vicare_up = 1 after a failed login")
	}
	clk.Advance(30 * time.Second)
	if up(t, reg) != 0 || api.logins != 1 {
		t.Errorf("vicare_up = %v, logins = %d: the login must not be retried within the interval", up(t, reg), api.logins)
	}
	clk.Advance(31 * time.Second)
	if up(t, reg) != 1 {
		t.Error("vicare_up = 0 after a successful login")
	}
	clk.Advance(61 * time.Second)
	if up(t, reg) != 1 || api.logins != 2 {
		t.Errorf("vicare_up = %v, logins = %d: a successful login is kept", up(t, reg), api.logins)
	}
}

func TestScrapesWithinTheIntervalGetCachedValues(t *testing.T) {
	clk := &clock{now: time.Unix(1000, 0)}
	api := &fakeAPI{
		devices:  devices("123", "serial", "0"),
		features: map[string]func() ([]vicare.Feature, error){"123/serial": answer(feature("heating.boiler.temperature", "0", value(50.0, "")))},
	}
	_, reg := newCollector(t, api, Options{PollInterval: time.Minute, Now: clk.Now})

	gather(t, reg)
	clk.Advance(time.Minute)
	wantSample(t, reg, "heating_boiler_temperature_value", gatewayLabels("0"), 50)
	if api.calls["123/serial"] != 1 {
		t.Errorf("API calls = %d, want 1 within the interval", api.calls["123/serial"])
	}
	clk.Advance(time.Second)
	gather(t, reg)
	if api.calls["123/serial"] != 2 {
		t.Errorf("API calls = %d, want 2 after the interval", api.calls["123/serial"])
	}
}

func TestFailedFetchReportsDownWithoutStaleMetrics(t *testing.T) {
	clk := &clock{now: time.Unix(1000, 0)}
	features := answer(feature("heating.boiler.temperature", "0", value(50.0, "")))
	api := &fakeAPI{
		devices:  devices("123", "serial", "0"),
		features: map[string]func() ([]vicare.Feature, error){"123/serial": func() ([]vicare.Feature, error) { return features() }},
	}
	_, reg := newCollector(t, api, Options{PollInterval: time.Minute, Now: clk.Now})

	wantSample(t, reg, "vicare_up", map[string]string{}, 1)
	wantSample(t, reg, "heating_boiler_temperature_value", gatewayLabels("0"), 50)

	features = failure(errors.New("API down"))
	clk.Advance(61 * time.Second)

	wantSample(t, reg, "vicare_up", map[string]string{}, 0)
	wantSample(t, reg, "vicare_device_up", gatewayLabels("0"), 0)
	if _, ok := sample(t, reg, "heating_boiler_temperature_value", gatewayLabels("0")); ok {
		t.Error("stale heating_boiler_temperature_value after a failed fetch")
	}
}

func TestRegisteringDoesNotLogIn(t *testing.T) {
	api := &fakeAPI{}
	newCollector(t, api, Options{})

	if api.logins != 0 {
		t.Errorf("logins = %d, want none before the first scrape", api.logins)
	}
}

func TestLogsInAgainWhenNoDeviceAnswers(t *testing.T) {
	clk := &clock{now: time.Unix(1000, 0)}
	api := &fakeAPI{
		devices:  devices("123", "serial", "0"),
		features: map[string]func() ([]vicare.Feature, error){"123/serial": failure(errors.New("token revoked"))},
	}
	_, reg := newCollector(t, api, Options{PollInterval: time.Minute, Now: clk.Now})

	if up(t, reg) != 0 {
		t.Error("vicare_up = 1, want 0")
	}
	clk.Advance(61 * time.Second)
	if up(t, reg) != 0 || api.logins != 2 {
		t.Errorf("vicare_up = %v, logins = %d, want 0 and 2", up(t, reg), api.logins)
	}
}

func TestDevicesOfAGatewayAreFetchedWithOneCall(t *testing.T) {
	api := &fakeAPI{
		devices: devices("123", "serial", "gateway", "0", "zigbee-1"),
		features: map[string]func() ([]vicare.Feature, error){"123/serial": answer(
			feature("gateway.wifi", "", value(-50.0, "")),
			feature("tcu.wifi", "gateway", value(-40.0, "")),
			feature("heating.boiler.temperature", "0", value(50.0, "")),
			feature("trv.temperature", "zigbee-1", value(20.0, "")),
		)},
	}
	_, reg := newCollector(t, api, Options{IgnoreDeviceIDs: []string{"gateway"}})

	wantSample(t, reg, "vicare_device_up", gatewayLabels("zigbee-1"), 1)
	wantSample(t, reg, "heating_boiler_temperature_value", gatewayLabels("0"), 50)
	families := gather(t, reg)
	for _, name := range []string{"gateway_wifi_value", "tcu_wifi_value"} {
		if _, ok := families[name]; ok {
			t.Errorf("metric %s of the ignored gateway is exported", name)
		}
	}
	if _, ok := sample(t, reg, "vicare_device_up", gatewayLabels("gateway")); ok {
		t.Error("the ignored gateway has a vicare_device_up")
	}
	if api.calls["123/serial"] != 1 {
		t.Errorf("API calls = %d, want 1", api.calls["123/serial"])
	}
}

func TestGatewayFeaturesWithoutDeviceIDBelongToTheGateway(t *testing.T) {
	api := &fakeAPI{
		devices: devices("123", "serial", "gateway", "0"),
		features: map[string]func() ([]vicare.Feature, error){"123/serial": answer(
			feature("gateway.wifi", "", map[string]vicare.Property{"active": {Value: true}}),
			feature("heating.boiler.temperature", "0", value(50.0, "")),
		)},
	}
	_, reg := newCollector(t, api, Options{IgnoreDeviceIDs: []string{"0"}})

	wantSample(t, reg, "gateway_wifi_active", gatewayLabels("gateway"), 1)
	if _, ok := gather(t, reg)["heating_boiler_temperature_value"]; ok {
		t.Error("the ignored device 0 is exported")
	}
}

func TestGatewayWithAllDevicesIgnoredIsNotCalled(t *testing.T) {
	api := &fakeAPI{devices: devices("123", "serial", "gateway")}
	_, reg := newCollector(t, api, Options{IgnoreDeviceIDs: []string{"gateway"}})

	if up(t, reg) != 1 {
		t.Error("vicare_up = 0, want 1 without devices to fetch")
	}
	if api.calls["123/serial"] != 0 {
		t.Errorf("API calls = %d, want none", api.calls["123/serial"])
	}
}

func TestFailedGatewayCallReportsAllItsDevicesDown(t *testing.T) {
	api := &fakeAPI{
		devices:  devices("123", "serial", "0", "zigbee-1"),
		features: map[string]func() ([]vicare.Feature, error){"123/serial": failure(errors.New("gateway offline"))},
	}
	_, reg := newCollector(t, api, Options{})

	if up(t, reg) != 0 {
		t.Error("vicare_up = 1, want 0")
	}
	wantSample(t, reg, "vicare_device_up", gatewayLabels("0"), 0)
	wantSample(t, reg, "vicare_device_up", gatewayLabels("zigbee-1"), 0)
	if api.calls["123/serial"] != 1 {
		t.Errorf("API calls = %d, want 1", api.calls["123/serial"])
	}
}

func TestDeviceWithoutFeaturesInTheGatewayAnswerIsReportedDown(t *testing.T) {
	api := &fakeAPI{
		devices:  devices("123", "serial", "0", "zigbee-1"),
		features: map[string]func() ([]vicare.Feature, error){"123/serial": answer(feature("heating.boiler", "0", nil))},
	}
	_, reg := newCollector(t, api, Options{})

	wantSample(t, reg, "vicare_up", map[string]string{}, 1)
	wantSample(t, reg, "vicare_device_up", gatewayLabels("0"), 1)
	wantSample(t, reg, "vicare_device_up", gatewayLabels("zigbee-1"), 0)
}

func TestFailingGatewayDoesNotHideAnotherGateway(t *testing.T) {
	api := &fakeAPI{
		devices: append(devices("1", "broken", "zigbee-1"), devices("2", "working", "0")...),
		features: map[string]func() ([]vicare.Feature, error){
			"1/broken":  failure(errors.New("gateway offline")),
			"2/working": answer(vicare.Feature{Feature: "heating.boiler.temperature", GatewayID: "working", DeviceID: "0", Properties: value(50.0, "")}),
		},
	}
	_, reg := newCollector(t, api, Options{})

	wantSample(t, reg, "vicare_up", map[string]string{}, 1)
	wantSample(t, reg, "vicare_device_up", map[string]string{"installation_id": "1", "gateway_id": "broken", "device_id": "zigbee-1"}, 0)
	wantSample(t, reg, "heating_boiler_temperature_value", map[string]string{"installation_id": "2", "gateway_id": "working", "device_id": "0"}, 50)
}

func TestMetricPrefix(t *testing.T) {
	tests := map[string]struct {
		prefix bool
		want   string
	}{
		"off by default": {false, "heating_boiler_temperature_value"},
		"on":             {true, "vicare_heating_boiler_temperature_value"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			api := &fakeAPI{
				devices:  devices("123", "serial", "0"),
				features: map[string]func() ([]vicare.Feature, error){"123/serial": answer(feature("heating.boiler.temperature", "0", value(50.0, "")))},
			}
			_, reg := newCollector(t, api, Options{MetricPrefix: tt.prefix})

			names := slices.Sorted(maps.Keys(gather(t, reg)))

			if want := slices.Sorted(slices.Values([]string{tt.want, "vicare_device_up", "vicare_up"})); !slices.Equal(names, want) {
				t.Errorf("metrics = %v, want %v", names, want)
			}
		})
	}
}
