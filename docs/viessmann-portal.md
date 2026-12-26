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

A failed login doesn't stop the exporter: it logs `Fetching metrics failed: <error>`, reports `vicare_up 0` and
tries again after `VICARE_POLL_INTERVAL`. The error names the cause:

| Symptom                                                                    | Cause                                                                                                                         |
|----------------------------------------------------------------------------|-------------------------------------------------------------------------------------------------------------------------------|
| `PyViCareInvalidConfigurationError`                                        | The client ID is unknown.                                                                                                     |
| `PyViCareInvalidCredentialsError`                                          | One of: the password isn't the developer portal one, `vicare://oauth-callback/everest` is not a redirect URI of the client, or reCAPTCHA is enabled. |

The most common cause is the password: the ViCare app login doesn't necessarily work here, the developer portal
login does.

## API usage

Each poll makes one API call per device that isn't ignored. With the default interval of 120 seconds that is
720 calls per device and day. Check the limits of your plan in the developer portal, and raise
`VICARE_POLL_INTERVAL` or ignore devices with `VICARE_IGNORE_DEVICE_IDS` if you hit them.
