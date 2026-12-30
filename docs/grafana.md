# Grafana dashboard

[`dashboards/vicare.json`](../dashboards/vicare.json) is an example dashboard for the exporter's metrics. It needs
Grafana 11 or newer and a Prometheus data source that scrapes the exporter.

| Row                              | Panels                                                                              |
|----------------------------------|-------------------------------------------------------------------------------------|
| Overview                         | outside, supply and hot water temperature, burner, open windows, devices up, API    |
| Rooms                            | measured temperature over time and now                                              |
| Boiler and hot water             | temperatures, burner modulation, burner starts per hour, operating program and mode |
| Heating curve                    | slope, shift, room setpoint, measured supply vs. the supply the curve asks for      |
| Energy                           | gas and power consumption of the day, gas this week, month and year                 |
| Target temperatures (collapsed)  | room and thermostat targets, difference to the normal target                        |
| Windows and devices (collapsed)  | window state, Zigbee link quality, device status over time                          |
| Thermostats                      | battery level per device, valve position per thermostat                             |

The heating curve panel calculates the supply temperature with the formula commonly used for Viessmann controllers:
`supply = setpoint + shift - slope * d * (1.4347 + 0.021 * d + 247.9e-6 * d²)` with `d = outside - setpoint`, where
`setpoint` is the room temperature of the circuit's active program (normal, reduced, comfort or eco). It is an
approximation; while the boiler heats hot water, the measured supply differs.

Tooltips show only the series under the mouse.

Prometheus adds the labels `instance` and, in Kubernetes, `pod` to the series it scrapes, so a restarted exporter
writes new series. Every query merges them with `max without (instance, pod)` around each metric, before it joins or
sums them, so a time range across a restart or rollout shows every room and device once.
`dashboards/dashboard_test.go` checks this for every query.

Rooms and thermostats are shown with the names from `VICARE_ROOM_NAMES` and `VICARE_DEVICE_NAMES`; unmapped ones
show as `room <id>` or their device ID. See [Names](configuration.md#names).

## Import

- **Grafana UI:** Dashboards → New → Import, upload `dashboards/vicare.json`. Pick the Prometheus data source
  afterwards in the dashboard's `Prometheus` variable.
- **Provisioning:** put the file into a folder read by a
  [dashboard provider](https://grafana.com/docs/grafana/latest/administration/provisioning/#dashboards).
- **Kubernetes with the Grafana sidecar** (e.g. kube-prometheus-stack): create a ConfigMap with the label the
  sidecar watches, by default `grafana_dashboard=1`, in the namespace the sidecar watches (by default Grafana's
  own):

  ```sh
  kubectl -n <grafana namespace> create configmap vicare-dashboard --from-file=vicare.json=dashboards/vicare.json
  kubectl -n <grafana namespace> label configmap vicare-dashboard grafana_dashboard=1
  ```

The variables at the top select the data source and, if Prometheus scrapes more than one, the installation.
