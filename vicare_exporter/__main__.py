import logging
import os
import signal
import sys
import threading

import dotenv
from prometheus_client import REGISTRY, start_http_server
from PyViCare.PyViCare import PyViCare

from vicare_exporter import LOGGER, ViCareCollector
from vicare_exporter.metrics import GATEWAY_DEVICE_ID, parse_name_mapping

if __name__ == "__main__":
    # .env from the working directory (or a parent), not from the code directory
    dotenv.load_dotenv(dotenv.find_dotenv(usecwd=True))

    logging.basicConfig(
        format="%(asctime)s :: %(levelname)s :: %(name)s :: %(message)s",
        level="INFO",
        stream=sys.stdout,
    )

    username = os.environ["VICARE_USERNAME"]
    client_id = os.environ["VICARE_CLIENT_ID"]
    metrics_port = int(os.getenv("VICARE_METRICS_PORT", "9100"))
    interval = int(os.getenv("VICARE_POLL_INTERVAL", "120"))
    log_level = os.getenv("VICARE_LOGLEVEL", "INFO")
    ignore_devices = os.getenv("VICARE_IGNORE_DEVICE_IDS", GATEWAY_DEVICE_ID).split(",")
    device_names = parse_name_mapping(os.getenv("VICARE_DEVICE_NAMES"))
    room_names = parse_name_mapping(os.getenv("VICARE_ROOM_NAMES"))
    metric_prefix = os.getenv("VICARE_METRIC_PREFIX", "false").strip().lower() == "true"

    LOGGER.setLevel(log_level)

    password = os.environ["VICARE_PASSWORD"]
    token_file = os.getenv("VICARE_TOKEN_FILE", ".vicare_token")

    def login() -> PyViCare:
        vicare = PyViCare()
        vicare.setCacheDuration(0)
        # one API call per gateway for all its devices instead of one per device
        vicare.loadViaGateway()
        vicare.initWithCredentials(
            username=username,
            password=password,
            client_id=client_id,
            token_file=token_file,
        )
        return vicare

    vicare_collector = ViCareCollector(
        vicare=None,
        ignore_devices=ignore_devices,
        min_fetch_interval_seconds=interval,
        device_names=device_names,
        room_names=room_names,
        login=login,
        metric_prefix=metric_prefix,
    )
    LOGGER.info(f"Start serving metrics on port {metrics_port}")
    LOGGER.info(f"Polling vicare features for user {username} every {interval} seconds")
    LOGGER.info(f"Using client id {client_id[:8]}***")
    if ignore_devices:
        LOGGER.info(f"Ignoring device ids: {ignore_devices}")

    REGISTRY.register(vicare_collector)
    start_http_server(port=metrics_port)
    # log in right away instead of on the first scrape; a failure is logged,
    # exported as vicare_up 0 and retried after the poll interval
    vicare_collector.fetch_features()

    stop_event = threading.Event()

    def do_stop(*_):
        LOGGER.info("Received stop signal.")
        stop_event.set()

    signal.signal(signal.SIGINT, do_stop)
    signal.signal(signal.SIGTERM, do_stop)
    stop_event.wait()
