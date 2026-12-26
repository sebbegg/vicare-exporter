import datetime
import logging
import threading
import time
from collections.abc import Callable, Iterable
from typing import Any

from prometheus_client.core import Metric
from prometheus_client.metrics_core import GaugeMetricFamily
from prometheus_client.registry import Collector
from prometheus_client.samples import Sample
from PyViCare.PyViCare import PyViCare
from PyViCare.PyViCareDeviceConfig import PyViCareDeviceConfig
from PyViCare.PyViCareServiceViaGateway import ViCareServiceViaGateway

LOGGER = logging.getLogger("vicare_exporter")

UNITS = {"kilowattHour": "kWh"}
# the gateway's own features come without deviceId
GATEWAY_DEVICE_ID = "gateway"

# optional prefix for the feature metrics (VICARE_METRIC_PREFIX), so all metrics
# are easy to find, e.g. in Grafana Explore; vicare_up and vicare_device_up have it
METRIC_PREFIX = "vicare_"

PROPERTY_NAMES = [
    "active",
    "currentDay",
    "day",
    "week",
    "month",
    "year",
    "hours",
    "shift",
    "slope",
    "starts",
    "status",
    "temperature",
    "value",
]


def _extract_component_id(feature_name) -> tuple[str | None, str | None, str]:
    parts = feature_name.split(".")
    prev = parts[0]
    for i, part in enumerate(parts[1:], start=1):
        if part.isdigit():
            component_id = part
            label = prev + "_id"
            name = "_".join(parts[:i] + parts[i + 1 :])
            return component_id, label, name
        prev = part

    return None, None, "_".join(parts)


def parse_name_mapping(value: str | None) -> dict[str, str]:
    """Parse "ID=Name,ID=Name" into a dict, e.g. for room or device names."""
    mapping = {}
    for entry in (value or "").split(","):
        if not entry.strip():
            continue
        key, sep, name = (part.strip() for part in entry.partition("="))
        if not sep or not key or not name:
            raise ValueError(
                f"Invalid name mapping entry {entry.strip()!r}, use ID=Name"
            )
        mapping[key] = name
    return mapping


class ViCareCollector(Collector):
    def __init__(
        self,
        vicare: PyViCare | None,
        ignore_devices: list[str],
        min_fetch_interval_seconds: int = 300,
        device_names: dict[str, str] | None = None,
        room_names: dict[str, str] | None = None,
        login: Callable[[], PyViCare] | None = None,
        metric_prefix: bool = False,
    ):
        # without a session, login() creates one on the next fetch, so a failed
        # login is retried instead of stopping the exporter
        self.vicare = vicare
        self.login = login
        # off by default, so existing dashboards and alerts keep working
        self._feature_prefix = METRIC_PREFIX if metric_prefix else ""
        self.ignore_devices = ignore_devices or []
        # the API doesn't provide the names set in the ViCare app
        self.device_names = device_names or {}
        self.room_names = room_names or {}
        self._data = None
        self._last_fetch = 0
        self._up = False
        # (installation_id, gateway_id, device_id) -> whether its fetch worked
        self._device_up: dict[tuple[str, str, str], bool] = {}
        # reentrant: collect() holds it while fetch_features() takes it again
        self._lock = threading.RLock()
        self.min_fetch_interval_seconds = min_fetch_interval_seconds

    def describe(self) -> Iterable[Metric]:
        # without describe(), registering calls collect(), which would log in
        # before the HTTP server starts
        return []

    def collect(self) -> Iterable[Metric]:
        # one family per metric name: devices and components sharing a feature
        # must not repeat its HELP/TYPE lines
        families: dict[tuple[str, str], GaugeMetricFamily] = {}
        # data and status of the same fetch, also with scrapes in parallel
        with self._lock:
            data = self.fetch_features()
            up = self._up
            device_up = self._device_up
        yield GaugeMetricFamily(
            "vicare_up",
            "1 if the last login and fetch from the ViCare API succeeded, else 0",
            value=1 if up else 0,
        )
        if device_up:
            devices = GaugeMetricFamily(
                "vicare_device_up",
                "1 if the last fetch of the device's features succeeded, else 0",
            )
            for (installation_id, gateway_id, device_id), ok in device_up.items():
                labels = self._device_labels(installation_id, gateway_id, device_id)
                devices.samples.append(Sample(devices.name, labels, 1 if ok else 0))
            yield devices
        for installation_id, features in data.items():
            for feature in features.get("data", []):
                for name, unit, labels, value in self._extract_feature_metrics(
                    feature, installation_id=installation_id
                ):
                    family = families.get((name, unit))
                    if family is None:
                        family = GaugeMetricFamily(name, name, unit=unit)
                        families[(name, unit)] = family
                    family.samples.append(Sample(family.name, labels, value))
        yield from families.values()

    def _device_labels(
        self, installation_id: str, gateway_id: str, device_id: str
    ) -> dict[str, str]:
        labels = {
            "installation_id": installation_id,
            "gateway_id": gateway_id,
            "device_id": device_id,
        }
        if device_name := self.device_names.get(device_id):
            labels["device_name"] = device_name
        return labels

    def _extract_feature_metrics(
        self, feature: dict, installation_id: str
    ) -> Iterable[tuple[str, str, dict[str, str], float]]:
        properties = feature.get("properties")

        # check if this is a heating circuit/burners or other "enumerated" metric
        # and extract a label for that
        component_id, component_label, metric_name = _extract_component_id(
            feature["feature"]
        )

        for property_name in PROPERTY_NAMES:
            if property_name not in properties:
                continue

            labels = self._device_labels(
                installation_id, feature["gatewayId"], _device_id(feature)
            )
            if component_label:
                labels[component_label] = component_id
            if component_label == "rooms_id" and (
                room_name := self.room_names.get(component_id)
            ):
                labels["room_name"] = room_name

            prop = properties[property_name]
            value = prop["value"]
            unit = UNITS.get(prop.get("unit"), prop.get("unit"))
            name = f"{self._feature_prefix}{metric_name}_{property_name}"

            # pick only the latest/current aggregation window as metric
            if property_name in {"day", "week", "month", "year"} and isinstance(
                value, list
            ):
                value = value[0] if len(value) > 0 else 0

            elif isinstance(value, str):
                labels["value"] = value
                value = 1

            yield name, unit or "", labels, value

    def fetch_features(self) -> dict[str, dict[str, Any]]:
        # scrapes and the first fetch at start may run in parallel
        with self._lock:
            now = time.time()
            if (
                self._data is not None
                and (now - self._last_fetch) <= self.min_fetch_interval_seconds
            ):
                LOGGER.debug(
                    "Yielding metrics cached at %s",
                    datetime.datetime.fromtimestamp(self._last_fetch),
                )
                return self._data

            LOGGER.info("Fetching metrics")
            # also on failure: retry only after the interval, so a wrong
            # password doesn't hit the login on every scrape
            self._last_fetch = now
            try:
                data, device_up = self._fetch_all_devices()
            except Exception as e:
                LOGGER.error("Fetching metrics failed: %s: %s", type(e).__name__, e)
                LOGGER.debug("Fetching metrics failed", exc_info=True)
                data, device_up, up = {}, {}, False
            else:
                up = not device_up or any(device_up.values())
                if not up:
                    LOGGER.error("Fetching metrics failed: no device answered")
            self._data, self._device_up, self._up = data, device_up, up
            if not up and self.login is not None:
                # log in again on the next attempt, e.g. after a revoked token
                self.vicare = None
            return self._data

    def _fetch_all_devices(
        self,
    ) -> tuple[dict[str, dict[str, Any]], dict[tuple[str, str, str], bool]]:
        if self.vicare is None:
            if self.login is None:
                raise RuntimeError("No ViCare session and no login configured")
            self.vicare = self.login()
        # all devices of an installation share its id: merge their features
        data: dict[str, dict[str, Any]] = {}
        device_up: dict[tuple[str, str, str], bool] = {}
        devices = [
            device
            for device in self.vicare.devices
            if device.device_id not in self.ignore_devices
        ]
        for call_devices in _group_by_api_call(devices):
            first = call_devices[0]
            keys = [
                (str(d.accessor.id), d.accessor.serial, d.device_id)
                for d in call_devices
            ]
            try:
                features = first.service.fetch_all_features(first.accessor)
                # PyViCare returns 4xx errors as JSON without raising
                if "data" not in features:
                    raise ValueError(
                        f"{features.get('statusCode')} {features.get('message')}"
                    )
            except Exception as e:
                # one broken device or gateway must not hide the others
                LOGGER.error(
                    "Fetching device %s failed: %s: %s",
                    ", ".join(d.device_id for d in call_devices),
                    type(e).__name__,
                    e,
                )
                LOGGER.debug("Fetching device failed", exc_info=True)
                device_up.update(dict.fromkeys(keys, False))
                continue
            installation = data.setdefault(str(first.accessor.id), {"data": []})
            if not _is_gateway_service(first):
                device_up.update(dict.fromkeys(keys, True))
                installation["data"].extend(features["data"])
                continue
            # one response for the whole gateway: keep the requested devices,
            # and report devices it has no features for as down
            device_ids = {d.device_id for d in call_devices}
            answered = set()
            for feature in features["data"]:
                device_id = _device_id(feature)
                if device_id in device_ids:
                    answered.add(device_id)
                    installation["data"].append(feature)
            for device, key in zip(call_devices, keys):
                device_up[key] = device.device_id in answered
        return data, device_up


def _device_id(feature: dict) -> str:
    return feature.get("deviceId", GATEWAY_DEVICE_ID)


def _is_gateway_service(device: PyViCareDeviceConfig) -> bool:
    return isinstance(device.service, ViCareServiceViaGateway)


def _group_by_api_call(
    devices: list[PyViCareDeviceConfig],
) -> list[list[PyViCareDeviceConfig]]:
    """Group devices whose features come from the same API call.

    With PyViCare.loadViaGateway(), all devices of a gateway share one service
    that returns the features of all of them in one call. Otherwise each
    device has its own call.
    """
    calls: dict[int, list[PyViCareDeviceConfig]] = {}
    for device in devices:
        key = id(device.service) if _is_gateway_service(device) else id(device)
        calls.setdefault(key, []).append(device)
    return list(calls.values())
