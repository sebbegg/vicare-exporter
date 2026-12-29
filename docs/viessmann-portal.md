# Viessmann developer portal

The exporter reads your data through the Viessmann API. For that you need your own API client in the
[Viessmann developer portal](https://app.developer.viessmann-climatesolutions.com/).

## Create the client

1. Log in to the developer portal. Use the same email and password for `VICARE_USERNAME` and `VICARE_PASSWORD`:
   the exporter logs in with the **developer portal** credentials, which can differ from your ViCare app login.
2. In the *Clients* section of the dashboard, click *Add*.
3. Create the client with these settings:

   | Setting          | Value                                                                    |
   |------------------|--------------------------------------------------------------------------|
   | Name             | any, e.g. `vicare-exporter`                                              |
   | Google reCAPTCHA | **Disabled**: the exporter logs in without a browser and can't solve it |
   | Redirect URIs    | `vicare://oauth-callback/everest`                                        |

4. Copy the **Client ID** into `VICARE_CLIENT_ID`. The client has no secret that you need.

Changes to an existing client can take a few minutes to reach all Viessmann login servers. Until then the
result of a login can change from one attempt to the next.

## Troubleshooting

A failed login doesn't stop the exporter: it logs `msg="Fetching metrics failed" err="<error>"`, reports `vicare_up 0` and
tries again after `VICARE_POLL_INTERVAL`. The error names the cause:

| Symptom                                                                    | Cause                                                                                                                         |
|----------------------------------------------------------------------------|-------------------------------------------------------------------------------------------------------------------------------|
| `unknown client ID`                                                        | The client ID is unknown.                                                                                                     |
| `invalid credentials`                                                      | One of: the password isn't the developer portal one, `vicare://oauth-callback/everest` is not a redirect URI of the client, or reCAPTCHA is enabled. |

The most common cause is the password: the ViCare app login doesn't necessarily work here, the developer portal
login does.

## API usage

Each poll makes one API call per gateway, which returns the features of all its devices, however many
thermostats are connected. Each login adds one call: at start, and again after a poll in which no device
answered. A gateway that keeps answering without any of your devices therefore causes a login on every poll.
With the default interval of 120 seconds that is 720 calls a day for one gateway.

Viessmann has stated limits of 1450 calls per 24 hours and 120 calls per 10 minutes for the free plan. Other
tools using the same account may count against them, so leave room: with `VICARE_POLL_INTERVAL=300` the exporter
makes 288 calls a day. Room temperatures typically change every few minutes, so longer intervals lose little.
A poll that hits the limit fails like any other API error: `vicare_up` is `0` until the next poll succeeds.
