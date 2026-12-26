# a stage of its own, so Dependabot keeps the uv version up to date
FROM ghcr.io/astral-sh/uv:0.14.0 AS uv

FROM python:3.15-alpine AS build

COPY --from=uv /uv /bin/uv

# use the image's Python, the runtime stage has the same one
ENV UV_LINK_MODE=copy \
    UV_PYTHON_DOWNLOADS=0

WORKDIR /app
COPY uv.lock pyproject.toml ./
RUN --mount=type=cache,target=/root/.cache/uv \
    uv sync --frozen --no-dev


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
