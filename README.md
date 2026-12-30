# ViCare Prometheus Exporter

vicare-exporter exports the features of your Viessmann appliances as Prometheus metrics, e.g. for your own
Grafana dashboards. It is a reimplementation in Go of the Python exporter
[sebbegg/vicare-exporter](https://github.com/sebbegg/vicare-exporter): a single binary that talks to the Viessmann
API directly.

## Quick start

1. Create an API client in the Viessmann developer portal: see [docs/viessmann-portal.md](docs/viessmann-portal.md).
2. Create a `.env` file:

   ```dotenv
   VICARE_CLIENT_ID=<client id>
   VICARE_USERNAME=<developer portal login email>
   VICARE_PASSWORD=<developer portal login password>
   ```

3. Build and start the exporter:

   ```sh
   docker build -t vicare-exporter .
   docker run -d --env-file .env -p 9100:9100 vicare-exporter
   ```

4. Check the metrics at `http://localhost:9100/metrics`. `vicare_up 1` means the login and the last fetch from
   the ViCare API worked.

Use the email and password you log in to the **developer portal** with. These can differ from your ViCare app
login. If `vicare_up` is `0` and the log shows `Fetching metrics failed` with `invalid credentials`, see
[troubleshooting](docs/viessmann-portal.md#troubleshooting).

## Kubernetes

The [prometheus-community Helm charts](https://github.com/prometheus-community/helm-charts) include a chart,
[`prometheus-vicare-exporter`](https://github.com/prometheus-community/helm-charts/tree/main/charts/prometheus-vicare-exporter).
Install it with:

```sh
kubectl create secret generic vicare \
  --from-literal=client-id=<client id> \
  --from-literal=username=<developer portal login email> \
  --from-literal=password=<developer portal login password>
helm install vicare oci://ghcr.io/prometheus-community/charts/prometheus-vicare-exporter \
  --set credentials.existingSecret=vicare
```

The chart's values cover the poll interval (300 seconds by default, to stay within the API limit), the room and
device names, and a `ServiceMonitor` for the Prometheus Operator. See the chart's README for all options.

## Documentation

| Page                                                   | Content                                                 |
|--------------------------------------------------------|---------------------------------------------------------|
| [Viessmann developer portal](docs/viessmann-portal.md) | Creating the API client, troubleshooting, API usage     |
| [Configuration](docs/configuration.md)                 | All `VICARE_*` environment variables, names, token file |
| [Metrics](docs/metrics.md)                             | How features become metrics, example output, Prometheus |
| [Grafana](docs/grafana.md)                             | Example dashboard and how to import it                  |

## Releases

Release Drafter keeps a draft release up to date with every PR merged into `main`. It groups the changes and
picks the next version from the PR titles, written as conventional commits: `feat:` raises the minor version,
`fix:`, `chore:` and others the patch version, and `!` (e.g. `feat!:`) or a `breaking` label the major version.
Publishing the draft creates the `v*` tag, and the `release` workflow then builds and pushes the image.

## Development

The exporter is written in Go. `make help` lists the tasks:

```sh
make check
make run
make image
```

`make check` runs `go vet`, the tests and golangci-lint, as CI does.

## Upgrading from the Python version

Earlier releases were the Python exporter of [sebbegg/vicare-exporter](https://github.com/sebbegg/vicare-exporter).
The `VICARE_*` variables, labels and values stay the same. What changes:

- **All metrics start with `vicare_`**, as with `VICARE_METRIC_PREFIX=true` before. The prefix isn't configurable
  anymore: if you used the metrics without it, update your queries and alerts, see [Prefix](docs/metrics.md#prefix).
- The token file is stored as JSON. The Python version's token file can't be read: the exporter logs in once
  and replaces it.
- The runtime metrics are `go_*` instead of `python_*`; the `process_*` metrics stay.
- Values are written without a trailing `.0` (`21` instead of `21.0`), which Prometheus reads the same.
- The log lines use the `key=value` format of Go's `log/slog`.
- A `.env` file read by the exporter itself (not Docker's `--env-file`) takes one `KEY=value` per line:
  `${NAME}` references aren't expanded anymore, and quoted values can't span several lines.
