# Grafana dashboard

[`dashboards/vicare.json`](../dashboards/vicare.json) is an example dashboard for the exporter's metrics. It needs
Grafana 11 or newer and a Prometheus data source that scrapes the exporter.

| Row                  | Panels                                                                                        |
|----------------------|-----------------------------------------------------------------------------------------------|
| Overview             | API status, devices up, outside, supply and hot water temperature, burner, open windows      |
| Rooms                | measured temperature, difference to the normal target, normal and reduced target, windows     |
| Thermostats          | target temperature, Zigbee signal, device status over time                                    |
| Boiler and hot water | temperatures, burner modulation, burner starts per hour, operating program and mode           |
| Energy               | gas and power consumption of the day, gas this week, month and year                           |

The dashboard expects the `vicare_` prefix (`VICARE_METRIC_PREFIX=true`). If your exporter runs without it, clear
the **Metric prefix** variable at the top of the dashboard; save the dashboard to keep that setting.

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
