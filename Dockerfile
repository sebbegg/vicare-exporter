FROM python:3.15-alpine AS build

ENV PIP_NO_CACHE_DIR=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    POETRY_VIRTUALENVS_IN_PROJECT=true \
    POETRY_VIRTUALENVS_OPTIONS_NO_PIP=true

RUN pip install poetry==2.5.3

WORKDIR /app
COPY poetry.lock pyproject.toml ./
RUN poetry install --no-root --only main


FROM python:3.15-alpine

ENV PATH="/app/.venv/bin:${PATH}" \
    PYTHONPATH=/app

# the virtualenv isn't relocatable: keep its path from the build stage
COPY --from=build /app/.venv /app/.venv
COPY vicare_exporter /app/vicare_exporter

# /data holds the token files: mount a volume there to keep them
RUN pip uninstall -y pip && \
    mkdir /data && \
    chown nobody:nobody /data

WORKDIR /data
# nobody:nobody, numeric so Kubernetes runAsNonRoot can verify it
USER 65534:65534

CMD [ "python", "-m", "vicare_exporter" ]
