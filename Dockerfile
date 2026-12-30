# build natively and cross-compile, instead of building under QEMU emulation
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build

ARG TARGETOS TARGETARCH

WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /vicare-exporter ./cmd && \
    mkdir /data


FROM scratch

COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /vicare-exporter /vicare-exporter
# /data holds the token file: mount a volume there to keep it
COPY --from=build --chown=65534:65534 /data /data

WORKDIR /data
# nobody:nobody, numeric so Kubernetes runAsNonRoot can verify it
USER 65534:65534

ENTRYPOINT [ "/vicare-exporter" ]
