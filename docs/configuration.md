# Configuration

The exporter is configured with environment variables. It also reads a `.env` file from the working
directory or one of its parents: one `KEY=value` per line, with an optional `export` prefix, `#` comments and
values in single or double quotes. `${NAME}` isn't expanded, so a `$` in a password stays. Variables already
set in the environment win. With Docker, pass the file with `--env-file .env` and write the values
without quotes: `--env-file` passes quotes on as part of the value. Mounting it to `/data/.env` works too,
but the file must be readable by the container user `nobody` (UID 65534).

| Variable                   | Default         | Description                                                                                    |
|----------------------------|-----------------|------------------------------------------------------------------------------------------------|
| `VICARE_CLIENT_ID`         | required        | Client ID from the [developer portal](viessmann-portal.md)                                     |
| `VICARE_USERNAME`          | required        | Email you log in to the developer portal with                                                  |
| `VICARE_PASSWORD`          | required        | Password you log in to the developer portal with (not necessarily the ViCare app password)     |
| `VICARE_TOKEN_FILE`        | `.vicare_token` | Where the login token is stored, relative to the working directory (`/data` in the container). Empty keeps it only in memory, so each start logs in. |
| `VICARE_METRICS_PORT`      | `9100`          | Port of the `/metrics` endpoint                                                                |
| `VICARE_POLL_INTERVAL`     | `120`           | Minimum seconds between two API polls, also before retrying a failed login. Scrapes in between get the cached values. |
| `VICARE_IGNORE_DEVICE_IDS` | `gateway`       | Comma-separated device IDs that aren't exported                                                |
| `VICARE_DEVICE_NAMES`      | (none)          | Names for devices as `ID=Name,ID=Name`, added as `device_name` label (see [Names](#names))   |
| `VICARE_ROOM_NAMES`        | (none)          | Names for rooms as `ID=Name,ID=Name`, added as `room_name` label (see [Names](#names))       |
| `VICARE_LOGLEVEL`          | `INFO`          | Log level of the exporter: `DEBUG`, `INFO`, `WARNING` or `ERROR`. `DEBUG` logs the API answers. |

Example `.env`:

```dotenv
VICARE_CLIENT_ID=<client id>
VICARE_USERNAME=<developer portal login email>
VICARE_PASSWORD=<developer portal login password>
VICARE_METRICS_PORT=9100
VICARE_POLL_INTERVAL=300
VICARE_IGNORE_DEVICE_IDS=gateway
VICARE_DEVICE_NAMES=zigbee-0000000000000001=Kitchen radiator,zigbee-0000000000000002=Office radiator
VICARE_ROOM_NAMES=1=Bedroom,9=Bathroom
```

## Device IDs

The exporter logs every device it finds after the login (`Device found: <model> (type=...)`), and every metric has a
`device_id` label. Typical IDs: `gateway` for the gateway itself, `0` for the boiler or heat pump,
`zigbee-<address>` for radiator thermostats and `RoomControl-1` for the room control.

## Names

The Viessmann API doesn't return the names of rooms and thermostats set in the ViCare app. Rooms only have
numbers (`rooms_id="1"`), thermostats only IDs (`device_id="zigbee-..."`). To get readable names in
Prometheus, map them yourself:

- `VICARE_ROOM_NAMES=1=Bedroom,9=Bathroom` adds `room_name="Bedroom"` to every metric with `rooms_id="1"`.
- `VICARE_DEVICE_NAMES=zigbee-0000000000000001=Kitchen radiator,zigbee-0000000000000002=Office radiator` adds
  `device_name="Kitchen radiator"` to every metric of device `zigbee-0000000000000001`.

Entries are separated by commas and split at the first `=`, so names can contain spaces and `=` but no commas.
IDs without an entry keep their metrics, just without the name label. An entry without `=`, ID or name stops
the exporter at start.

To find out which ID is which:

- **Thermostats:** change the target temperature of one thermostat in the app and watch which
  `vicare_trv_temperature_value_celsius` series follows.
- **Rooms:** change the target temperature of one room in the app and watch which
  `vicare_rooms_temperature_levels_normal_heating_temperature_celsius` series follows. The numbers usually follow the
  order in which the rooms were created in the app.

## Token file

At start, the exporter reuses the token from `VICARE_TOKEN_FILE` if the file exists. Otherwise it logs in with
username and password and stores the new token there, as JSON readable only by its owner. When the token
expires or the API rejects it, the exporter logs in again on its own. A token file it can't read, such as the one
of the Python version, is replaced by a new login. The file holds a token with access to your account: don't share
or commit it.

**Changing `VICARE_USERNAME`, `VICARE_PASSWORD` or `VICARE_CLIENT_ID` doesn't replace an existing token.**
Delete the token file and restart, otherwise the exporter keeps using the previous account or client.

The container runs as `nobody` (UID and GID 65534) with `/data` as working directory, so the token file ends up
in `/data`. Without a volume it's gone with the container, and the next container simply logs in again: no
volume is needed. If you mount one on `/data`, a new named Docker volume gets the right owner automatically,
and in Kubernetes `securityContext.fsGroup: 65534` makes it writable. The
[Helm chart](../README.md#kubernetes) sets this and mounts an `emptyDir` on `/data`.
