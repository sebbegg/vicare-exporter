import json
import logging
import sys
import typing
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import create_autospec

import pytest
from prometheus_client.exposition import generate_latest
from prometheus_client.registry import CollectorRegistry
from PyViCare.PyViCareDeviceConfig import PyViCareDeviceConfig
from PyViCare.PyViCareService import ViCareDeviceAccessor, ViCareService
from PyViCare.PyViCareServiceViaGateway import ViCareServiceViaGateway

from vicare_exporter.metrics import (
    LOGGER,
    ViCareCollector,
    _extract_component_id,
    parse_name_mapping,
)


@pytest.fixture(scope="session", autouse=True)
def _debug_log():
    logging.basicConfig(
        format="%(asctime)s :: %(name)s :: %(message)s", level="INFO", stream=sys.stdout
    )
    LOGGER.setLevel("DEBUG")


@pytest.mark.parametrize(
    ["feature", "label", "component_id", "name"],
    [
        (
            "heating.circuits.0.operating.programs.active",
            "circuits_id",
            "0",
            "heating_circuits_operating_programs_active",
        ),
        (
            "heating.burners.0.modulation",
            "burners_id",
            "0",
            "heating_burners_modulation",
        ),
        (
            "heating.burners.10.modulation",
            "burners_id",
            "10",
            "heating_burners_modulation",
        ),
    ],
)
def test_component_id_extractor(feature: str, label: str, component_id: str, name: str):
    feature_id, feature_label, feature_name = _extract_component_id(feature)
    assert feature_id == component_id
    assert feature_label == label
    assert feature_name == name


tests_folder = Path(__file__).parent
data_paths = sorted((tests_folder / "data").glob("*_data.json"))


def _find_feature(
    feature: str, property: str, devices_data: dict[str, dict[str, typing.Any]]
) -> float:
    for data in devices_data.values():
        for datapoint in data["data"]:
            if datapoint["feature"] == feature:
                value = datapoint["properties"][property]["value"]
                if isinstance(value, list):
                    return value[0]
                else:
                    return value

    raise KeyError(f"No feature {feature} in {devices_data}")


CHECKS = {
    "heating_solar_sensors_temperature_dhw_value_celsius": (
        "heating.solar.sensors.temperature.dhw",
        "value",
    ),
    "heating_solar_sensors_temperature_collector_value_celsius": (
        "heating.solar.sensors.temperature.collector",
        "value",
    ),
    "heating_power_consumption_total_day_kWh": (
        "heating.power.consumption.total",
        "day",
    ),
    "heating_dhw_sensors_temperature_hotWaterStorage_value_celsius": (
        "heating.dhw.sensors.temperature.hotWaterStorage",
        "value",
    ),
    "heating_burners_automatic_status": (
        "heating.burners.0.automatic",
        "status",
    ),
    "heating_burners_modulation_value_percent": (
        "heating.burners.0.modulation",
        "value",
    ),
    "heating_boiler_temperature_value_celsius": (
        "heating.boiler.temperature",
        "value",
    ),
    "heating_dhw_sensors_temperature_dhwCylinder_value_celsius": (
        "heating.dhw.sensors.temperature.dhwCylinder",
        "value",
    ),
    "heating_dhw_sensors_temperature_dhwCylinder_status": (
        "heating.dhw.sensors.temperature.dhwCylinder",
        "status",
    ),
}


@pytest.mark.parametrize("data_file", data_paths, ids=[dp.stem for dp in data_paths])
def test_data(data_file: str):
    with open(data_file, "r") as fp:
        test_data = json.load(fp)

    collector = ViCareCollector(vicare=None, ignore_devices=[])
    registry = CollectorRegistry()
    registry.register(collector)

    def mock_fetch():
        return test_data

    collector.fetch_features = mock_fetch
    prom_out = generate_latest(registry).decode("utf-8")
    print(prom_out)

    metric_values = {}
    for m in collector.collect():
        metric_values[m.name] = m.samples[0].labels.get("value", m.samples[0].value)

    for metric_name, (feature, prop) in CHECKS.items():
        assert metric_values[metric_name] == _find_feature(feature, prop, test_data)


def testfetch_features_uses_device_accessor():
    accessor = ViCareDeviceAccessor(123, "serial", "0")
    ignored = ViCareDeviceAccessor(123, "serial", "1")
    service = create_autospec(ViCareService, instance=True)
    service.fetch_all_features.return_value = {"data": []}
    vicare = SimpleNamespace(
        devices=[
            PyViCareDeviceConfig(accessor, service, "model", "online"),
            PyViCareDeviceConfig(ignored, service, "model", "online"),
        ]
    )

    collector = ViCareCollector(vicare=vicare, ignore_devices=["1"])

    assert collector.fetch_features() == {"123": {"data": []}}
    service.fetch_all_features.assert_called_once_with(accessor)


def testfetch_features_keeps_all_devices_of_an_installation():
    boiler = ViCareDeviceAccessor(123, "serial", "0")
    trv = ViCareDeviceAccessor(123, "serial", "zigbee-1")
    service = create_autospec(ViCareService, instance=True)
    service.fetch_all_features.side_effect = lambda accessor: {
        "data": [{"feature": "f", "deviceId": accessor.device_id}]
    }
    vicare = SimpleNamespace(
        devices=[
            PyViCareDeviceConfig(boiler, service, "model", "online"),
            PyViCareDeviceConfig(trv, service, "model", "online"),
        ]
    )

    collector = ViCareCollector(vicare=vicare, ignore_devices=[])

    assert collector.fetch_features() == {
        "123": {
            "data": [
                {"feature": "f", "deviceId": "0"},
                {"feature": "f", "deviceId": "zigbee-1"},
            ]
        }
    }


def test_devices_with_the_same_feature_share_one_metric_family():
    def trv(device_id, temperature):
        return {
            "feature": "trv.temperature",
            "gatewayId": "gw",
            "deviceId": device_id,
            "properties": {"value": {"value": temperature, "unit": "celsius"}},
        }

    collector = ViCareCollector(vicare=None, ignore_devices=[])
    collector.fetch_features = lambda: {
        "1": {"data": [trv("zigbee-1", 20.5), trv("zigbee-2", 21.0)]}
    }
    registry = CollectorRegistry()
    registry.register(collector)

    lines = generate_latest(registry).decode().splitlines()

    assert lines.count("# TYPE trv_temperature_value_celsius gauge") == 1
    samples = [line for line in lines if line.startswith("trv_temperature")]
    assert len(samples) == 2
    assert any('device_id="zigbee-2"' in s and s.endswith(" 21.0") for s in samples)


@pytest.mark.parametrize(
    ["value", "expected"],
    [
        ("", {}),
        (None, {}),
        ("0=Living room", {"0": "Living room"}),
        (
            " 1 = Bedroom , zigbee-1=Kitchen radiator,, ",
            {"1": "Bedroom", "zigbee-1": "Kitchen radiator"},
        ),
        ("RoomControl-1=Raum=Steuerung", {"RoomControl-1": "Raum=Steuerung"}),
    ],
)
def test_parse_name_mapping(value, expected):
    assert parse_name_mapping(value) == expected


@pytest.mark.parametrize("value", ["Living room", "=Living room", "1="])
def test_parse_name_mapping_rejects_invalid_entries(value):
    with pytest.raises(ValueError, match="ID=Name"):
        parse_name_mapping(value)


def test_names_are_added_as_labels():
    features = [
        {
            "feature": "trv.temperature",
            "gatewayId": "gw",
            "deviceId": "zigbee-1",
            "properties": {"value": {"value": 20, "unit": "celsius"}},
        },
        {
            "feature": "trv.temperature",
            "gatewayId": "gw",
            "deviceId": "zigbee-2",
            "properties": {"value": {"value": 18, "unit": "celsius"}},
        },
        {
            "feature": "rooms.1.sensors.temperature",
            "gatewayId": "gw",
            "deviceId": "RoomControl-1",
            "properties": {"value": {"value": 17.5, "unit": "celsius"}},
        },
    ]
    collector = ViCareCollector(
        vicare=None,
        ignore_devices=[],
        device_names={"zigbee-1": "Kitchen radiator"},
        room_names={"1": "Bedroom"},
    )
    collector.fetch_features = lambda: {"1": {"data": features}}

    labels = {
        (sample.name, sample.labels["device_id"]): sample.labels
        for family in collector.collect()
        for sample in family.samples
        if sample.name != "vicare_up"
    }

    assert (
        labels[("trv_temperature_value_celsius", "zigbee-1")]["device_name"]
        == "Kitchen radiator"
    )
    assert "device_name" not in labels[("trv_temperature_value_celsius", "zigbee-2")]
    room = labels[("rooms_sensors_temperature_value_celsius", "RoomControl-1")]
    assert room["room_name"] == "Bedroom"
    assert room["rooms_id"] == "1"


def _vicare_with(service, *device_ids):
    return SimpleNamespace(
        devices=[
            PyViCareDeviceConfig(
                ViCareDeviceAccessor(123, "serial", device_id), service, "m", "online"
            )
            for device_id in device_ids
        ]
    )


def _up(collector: ViCareCollector) -> float:
    registry = CollectorRegistry()
    registry.register(collector)
    return registry.get_sample_value("vicare_up")


def test_failed_login_keeps_serving_and_retries_after_the_interval(monkeypatch):
    from PyViCare.PyViCareUtils import PyViCareInvalidCredentialsError

    now = [1000.0]
    monkeypatch.setattr("vicare_exporter.metrics.time.time", lambda: now[0])
    service = create_autospec(ViCareService, instance=True)
    service.fetch_all_features.return_value = {"data": []}
    vicare = _vicare_with(service, "0")
    attempts = []

    def login():
        attempts.append(now[0])
        if len(attempts) == 1:
            raise PyViCareInvalidCredentialsError()
        return vicare

    collector = ViCareCollector(
        vicare=None, ignore_devices=[], min_fetch_interval_seconds=60, login=login
    )

    assert _up(collector) == 0
    now[0] += 30
    assert _up(collector) == 0
    assert len(attempts) == 1, "login must not be retried within the interval"

    now[0] += 31
    assert _up(collector) == 1
    now[0] += 61
    assert _up(collector) == 1
    assert len(attempts) == 2, "a successful login is kept"


def test_failed_fetch_reports_down_without_stale_metrics(monkeypatch):
    now = [1000.0]
    monkeypatch.setattr("vicare_exporter.metrics.time.time", lambda: now[0])
    service = create_autospec(ViCareService, instance=True)
    service.fetch_all_features.return_value = {
        "data": [
            {
                "feature": "heating.boiler.temperature",
                "gatewayId": "g",
                "deviceId": "0",
                "isEnabled": True,
                "properties": {"value": {"type": "number", "value": 50}},
            }
        ]
    }
    vicare = _vicare_with(service, "0")
    collector = ViCareCollector(
        vicare=vicare, ignore_devices=[], min_fetch_interval_seconds=60
    )
    registry = CollectorRegistry()
    registry.register(collector)
    labels = {"gateway_id": "g", "device_id": "0", "installation_id": "123"}

    assert registry.get_sample_value("vicare_up") == 1
    assert registry.get_sample_value("heating_boiler_temperature_value", labels) == 50

    service.fetch_all_features.side_effect = ConnectionError("API down")
    now[0] += 61

    assert registry.get_sample_value("vicare_up") == 0
    assert registry.get_sample_value("heating_boiler_temperature_value", labels) is None


def test_registering_does_not_log_in():
    attempts = []
    collector = ViCareCollector(
        vicare=None, ignore_devices=[], login=lambda: attempts.append(1)
    )

    # like prometheus_client.REGISTRY, which calls collect() without describe()
    CollectorRegistry(auto_describe=True).register(collector)

    assert attempts == []


def test_error_response_without_data_reports_down():
    service = create_autospec(ViCareService, instance=True)
    # PyViCare returns 4xx errors like this one without raising
    service.fetch_all_features.return_value = {
        "statusCode": 404,
        "error": "Not Found",
        "message": "DEVICE_NOT_FOUND",
    }
    vicare = _vicare_with(service, "0")
    collector = ViCareCollector(vicare=vicare, ignore_devices=[])

    assert _up(collector) == 0


def test_failing_device_is_skipped_and_reported():
    service = create_autospec(ViCareService, instance=True)
    service.fetch_all_features.side_effect = lambda accessor: (
        {"statusCode": 404, "message": "DEVICE_NOT_FOUND"}
        if accessor.device_id == "zigbee-1"
        else {"data": [{"feature": "f", "deviceId": accessor.device_id}]}
    )
    collector = ViCareCollector(
        vicare=_vicare_with(service, "0", "zigbee-1"), ignore_devices=[]
    )
    registry = CollectorRegistry()
    registry.register(collector)
    labels = {"installation_id": "123", "gateway_id": "serial"}

    assert registry.get_sample_value("vicare_up") == 1
    assert (
        registry.get_sample_value("vicare_device_up", labels | {"device_id": "0"}) == 1
    )
    assert (
        registry.get_sample_value(
            "vicare_device_up", labels | {"device_id": "zigbee-1"}
        )
        == 0
    )
    assert collector.fetch_features() == {
        "123": {"data": [{"feature": "f", "deviceId": "0"}]}
    }


def test_logs_in_again_when_no_device_answers(monkeypatch):
    now = [1000.0]
    monkeypatch.setattr("vicare_exporter.metrics.time.time", lambda: now[0])
    service = create_autospec(ViCareService, instance=True)
    service.fetch_all_features.side_effect = ConnectionError("token revoked")
    logins = []

    def login():
        logins.append(now[0])
        return _vicare_with(service, "0")

    collector = ViCareCollector(
        vicare=None, ignore_devices=[], min_fetch_interval_seconds=60, login=login
    )

    assert _up(collector) == 0
    now[0] += 61
    assert _up(collector) == 0
    assert len(logins) == 2


def test_supplied_session_is_kept_without_a_login(monkeypatch):
    now = [1000.0]
    monkeypatch.setattr("vicare_exporter.metrics.time.time", lambda: now[0])
    service = create_autospec(ViCareService, instance=True)
    service.fetch_all_features.side_effect = [ConnectionError("API down"), {"data": []}]
    collector = ViCareCollector(
        vicare=_vicare_with(service, "0"),
        ignore_devices=[],
        min_fetch_interval_seconds=60,
    )

    assert _up(collector) == 0
    now[0] += 61
    assert _up(collector) == 1


def test_devices_stay_reported_down_when_all_fail():
    service = create_autospec(ViCareService, instance=True)
    service.fetch_all_features.side_effect = ConnectionError("API down")
    collector = ViCareCollector(vicare=_vicare_with(service, "0"), ignore_devices=[])
    registry = CollectorRegistry()
    registry.register(collector)
    labels = {"installation_id": "123", "gateway_id": "serial", "device_id": "0"}

    assert registry.get_sample_value("vicare_up") == 0
    assert registry.get_sample_value("vicare_device_up", labels) == 0


def test_devices_of_a_gateway_are_fetched_with_one_call():
    service = create_autospec(ViCareServiceViaGateway, instance=True)
    service.fetch_all_features.return_value = {
        "data": [
            {"feature": "gateway.wifi"},
            {"feature": "tcu.wifi", "deviceId": "gateway"},
            {"feature": "heating.boiler", "deviceId": "0"},
            {"feature": "trv.temperature", "deviceId": "zigbee-1"},
        ]
    }
    collector = ViCareCollector(
        vicare=_vicare_with(service, "gateway", "0", "zigbee-1"),
        ignore_devices=["gateway"],
    )
    registry = CollectorRegistry()
    registry.register(collector)
    labels = {"installation_id": "123", "gateway_id": "serial"}

    assert collector.fetch_features() == {
        "123": {
            "data": [
                {"feature": "heating.boiler", "deviceId": "0"},
                {"feature": "trv.temperature", "deviceId": "zigbee-1"},
            ]
        }
    }
    assert service.fetch_all_features.call_count == 1
    assert (
        registry.get_sample_value(
            "vicare_device_up", labels | {"device_id": "zigbee-1"}
        )
        == 1
    )


def test_gateway_features_without_device_id_belong_to_the_gateway():
    service = create_autospec(ViCareServiceViaGateway, instance=True)
    service.fetch_all_features.return_value = {
        "data": [
            {"feature": "gateway.wifi"},
            {"feature": "heating.boiler", "deviceId": "0"},
        ]
    }
    collector = ViCareCollector(
        vicare=_vicare_with(service, "gateway", "0"), ignore_devices=["0"]
    )

    assert collector.fetch_features() == {
        "123": {"data": [{"feature": "gateway.wifi"}]}
    }


def test_failed_gateway_call_reports_all_its_devices_down():
    service = create_autospec(ViCareServiceViaGateway, instance=True)
    service.fetch_all_features.side_effect = ConnectionError("gateway offline")
    collector = ViCareCollector(
        vicare=_vicare_with(service, "0", "zigbee-1"), ignore_devices=[]
    )

    assert _up(collector) == 0
    assert service.fetch_all_features.call_count == 1


def test_gateway_features_are_labelled_with_the_gateway_device():
    service = create_autospec(ViCareServiceViaGateway, instance=True)
    service.fetch_all_features.return_value = {
        "data": [
            {
                "feature": "gateway.wifi",
                "gatewayId": "serial",
                "properties": {"active": {"type": "boolean", "value": True}},
            }
        ]
    }
    collector = ViCareCollector(
        vicare=_vicare_with(service, "gateway"), ignore_devices=[]
    )
    registry = CollectorRegistry()
    registry.register(collector)
    labels = {"installation_id": "123", "gateway_id": "serial"}

    assert (
        registry.get_sample_value(
            "gateway_wifi_active", labels | {"device_id": "gateway"}
        )
        == 1
    )


def test_device_without_features_in_the_gateway_response_is_reported_down():
    service = create_autospec(ViCareServiceViaGateway, instance=True)
    service.fetch_all_features.return_value = {
        "data": [{"feature": "heating.boiler", "deviceId": "0", "properties": {}}]
    }
    collector = ViCareCollector(
        vicare=_vicare_with(service, "0", "zigbee-1"), ignore_devices=[]
    )
    registry = CollectorRegistry()
    registry.register(collector)
    labels = {"installation_id": "123", "gateway_id": "serial"}

    assert registry.get_sample_value("vicare_up") == 1
    assert (
        registry.get_sample_value("vicare_device_up", labels | {"device_id": "0"}) == 1
    )
    assert (
        registry.get_sample_value(
            "vicare_device_up", labels | {"device_id": "zigbee-1"}
        )
        == 0
    )


def test_failing_gateway_does_not_hide_another_gateway():
    broken = create_autospec(ViCareServiceViaGateway, instance=True)
    broken.fetch_all_features.side_effect = ConnectionError("gateway offline")
    working = create_autospec(ViCareServiceViaGateway, instance=True)
    working.fetch_all_features.return_value = {
        "data": [{"feature": "heating.boiler", "deviceId": "0"}]
    }
    vicare = SimpleNamespace(
        devices=[
            PyViCareDeviceConfig(
                ViCareDeviceAccessor(1, "broken", "zigbee-1"), broken, "m", "online"
            ),
            PyViCareDeviceConfig(
                ViCareDeviceAccessor(2, "working", "0"), working, "m", "online"
            ),
        ]
    )
    collector = ViCareCollector(vicare=vicare, ignore_devices=[])

    registry = CollectorRegistry()
    registry.register(collector)

    assert collector.fetch_features() == {
        "2": {"data": [{"feature": "heating.boiler", "deviceId": "0"}]}
    }
    assert registry.get_sample_value("vicare_up") == 1
    broken_labels = {"installation_id": "1", "gateway_id": "broken"}
    assert (
        registry.get_sample_value(
            "vicare_device_up", broken_labels | {"device_id": "zigbee-1"}
        )
        == 0
    )


def test_device_status_carries_the_mapped_device_name():
    service = create_autospec(ViCareService, instance=True)
    service.fetch_all_features.return_value = {"data": []}
    collector = ViCareCollector(
        vicare=_vicare_with(service, "0", "zigbee-1"),
        ignore_devices=[],
        device_names={"zigbee-1": "Kitchen radiator"},
    )
    registry = CollectorRegistry()
    registry.register(collector)
    labels = {"installation_id": "123", "gateway_id": "serial"}

    assert (
        registry.get_sample_value(
            "vicare_device_up",
            labels | {"device_id": "zigbee-1", "device_name": "Kitchen radiator"},
        )
        == 1
    )
    assert (
        registry.get_sample_value("vicare_device_up", labels | {"device_id": "0"}) == 1
    )


def _metric_names(data_file, **kwargs) -> set[str]:
    with open(data_file) as fp:
        test_data = json.load(fp)
    collector = ViCareCollector(vicare=None, ignore_devices=[], **kwargs)
    collector.fetch_features = lambda: test_data
    return {family.name for family in collector.collect()}


@pytest.mark.parametrize("data_file", data_paths, ids=[dp.stem for dp in data_paths])
def test_feature_metrics_have_no_prefix_by_default(data_file):
    names = _metric_names(data_file)

    assert "vicare_up" in names
    assert "heating_boiler_temperature_value_celsius" in names
    assert {n for n in names if n.startswith("vicare_")} <= {
        "vicare_up",
        "vicare_device_up",
    }


@pytest.mark.parametrize("data_file", data_paths, ids=[dp.stem for dp in data_paths])
def test_every_metric_starts_with_the_prefix_once_when_enabled(data_file):
    names = _metric_names(data_file, metric_prefix=True)

    assert "vicare_up" in names
    assert "vicare_heating_boiler_temperature_value_celsius" in names
    assert all(name.startswith("vicare_") for name in names)
    assert not any(name.startswith("vicare_vicare_") for name in names)
