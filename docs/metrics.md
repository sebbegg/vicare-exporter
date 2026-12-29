# Metrics

The exporter doesn't have a fixed list of metrics. It turns every feature that the Viessmann API reports for
your devices into gauges, so the metrics depend on your devices. All metrics are served at
`http://<host>:9100/metrics`.

## How a feature becomes a metric

A feature like `heating.burners.0.statistics` has properties such as `hours` and `starts`. Each known
property becomes one gauge:

| Part        | Rule                                                                                                                | Example                                         |
|-------------|---------------------------------------------------------------------------------------------------------------------|-------------------------------------------------|
| Name        | feature name with `.` replaced by `_`, plus the property name; optionally prefixed with `vicare_`                 | `heating_burners_statistics_starts`             |
| Component   | the first number in the feature name is removed from the name and becomes a label named after the part before it  | `burners_id="0"`                                |
| Unit        | the property's unit is appended to the name; `kilowattHour` becomes `kWh`                                          | `heating_gas_consumption_heating_day_kWh`       |
| Labels      | always `installation_id`, `gateway_id` and `device_id`                                                              | `device_id="0"`                                 |
| Names       | `device_name` and `room_name`, only for IDs mapped in [the configuration](configuration.md#names)                 | `room_name="Bedroom"`                      |

With `VICARE_METRIC_PREFIX=true`, every feature metric starts with `vicare_` too, see [Prefix](#prefix).

A unit with a `/`, such as `liter/hour`, stays in the name for scrapers that accept UTF-8 metric names, such as
Prometheus 3 (`{"heating_..._value_liter/hour"}`), and becomes `_liter_hour` for older ones.

The gateway's own features carry no device ID in the API; they get `device_id="gateway"` (up to v0.6.0:
`"none"`). They are only exported when `gateway` is removed from `VICARE_IGNORE_DEVICE_IDS`.

Exported properties: `active`, `currentDay`, `day`, `week`, `month`, `year`, `hours`, `shift`, `slope`, `starts`,
`status`, `temperature` and `value`. Other properties are skipped.

Values:

- Numbers are exported as they are, booleans as `1` and `0`.
- For `day`, `week`, `month` and `year`, the API returns a list of periods, newest first. Only the current
  period (the first entry) is exported.
- Text values (e.g. a status or an operating program) become a `value` label on a gauge with value `1`.

## Example

Excerpt from the output for the boiler in [`internal/collector/testdata/0_ANng_data.json`](../internal/collector/testdata/0_ANng_data.json):

```text
heating_sensors_temperature_outside_value_celsius{device_id="0",gateway_id="123456789",installation_id="1"} 11.1
heating_dhw_temperature_main_value_celsius{device_id="0",gateway_id="123456789",installation_id="1"} 55
heating_burners_modulation_value_percent{burners_id="0",device_id="0",gateway_id="123456789",installation_id="1"} 0
heating_burners_statistics_hours_hour{burners_id="0",device_id="0",gateway_id="123456789",installation_id="1"} 8147
heating_burners_statistics_starts{burners_id="0",device_id="0",gateway_id="123456789",installation_id="1"} 42281
heating_circuits_heating_curve_slope{circuits_id="0",device_id="0",gateway_id="123456789",installation_id="1"} 0.8
heating_circuits_operating_programs_active_value{circuits_id="0",device_id="0",gateway_id="123456789",installation_id="1",value="normal"} 1
heating_sensors_temperature_outside_status{device_id="0",gateway_id="123456789",installation_id="1",value="connected"} 1
heating_gas_consumption_heating_day_kWh{device_id="0",gateway_id="123456789",installation_id="1"} 7
heating_gas_consumption_heating_year_kWh{device_id="0",gateway_id="123456789",installation_id="1"} 2389
```

This file alone gives 81 samples. Radiator thermostats and room controls add their own, e.g.
`trv_temperature_value_celsius` per thermostat.

## Prefix

`vicare_up` and `vicare_device_up` always start with `vicare_`. The feature metrics don't by default, so existing
dashboards and alerts keep working. `VICARE_METRIC_PREFIX=true` prefixes them as well, e.g.
`heating_burners_active` becomes `vicare_heating_burners_active`, so Grafana Explore and PromQL autocompletion list
all of the exporter's metrics together. Switching it on renames every feature metric: update your queries at the
same time. The [example dashboard](grafana.md) expects the prefix by default; its **Metric prefix** variable switches it off.

## `vicare_up`

`vicare_up` is `1` when the login and the last fetch from the ViCare API worked, and `0` otherwise: when the login
fails or no device answers. Then the exporter keeps running, exports no ViCare metrics, and logs in again after
`VICARE_POLL_INTERVAL`. Alert on it, for example with `vicare_up == 0` for 15 minutes.

`vicare_device_up{device_id="..."}` is the same per device, with `device_name` for mapped devices. All devices of a
gateway are fetched with one API call: when that call fails, all of them get `0` and no metrics, while devices of other gateways are still exported. A
device the response has no features for also gets `0`. To leave a device out of the metrics, add it to
`VICARE_IGNORE_DEVICE_IDS`; the gateway call still returns its features, they are just dropped. Only when all
devices of a gateway are ignored is its call skipped.

## Prometheus

[`example/prometheus.yml`](../example/prometheus.yml) has a scrape config, and
[`docker-compose.yaml`](../docker-compose.yaml) starts the exporter together with Prometheus and Grafana.
Scraping more often than `VICARE_POLL_INTERVAL` is fine: scrapes in between get the cached values.
