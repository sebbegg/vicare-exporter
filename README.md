# ViCare Prometheus Exporter

vicare-exporter exports the features of your Viessmann appliances as Prometheus metrics, e.g. for your own
Grafana dashboards. It talks to the Viessmann API through [PyViCare](https://github.com/openviess/PyViCare).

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
login. If `vicare_up` is `0` and the log shows `Fetching metrics failed: PyViCareInvalidCredentialsError`, see
[troubleshooting](docs/viessmann-portal.md#troubleshooting).

## Documentation

| Page                                                   | Content                                                 |
|--------------------------------------------------------|---------------------------------------------------------|
| [Viessmann developer portal](docs/viessmann-portal.md) | Creating the API client, troubleshooting, API usage     |
| [Configuration](docs/configuration.md)                 | All `VICARE_*` environment variables, names, token file |
| [Metrics](docs/metrics.md)                             | How features become metrics, example output, Prometheus |

## Releases

Release Drafter keeps a draft release up to date with every PR merged into `main`. It groups the changes and
picks the next version from the PR titles, written as conventional commits: `feat:` raises the minor version,
`fix:`, `chore:` and others the patch version, and `!` (e.g. `feat!:`) or a `breaking` label the major version.
Publishing the draft creates the `v*` tag, and the `release` workflow then builds and pushes the image.

## Development

The project uses [uv](https://docs.astral.sh/uv/):

```sh
uv sync
uv run pre-commit run --all-files
uv run pytest
```
