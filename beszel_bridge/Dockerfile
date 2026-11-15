ARG BUILD_FROM=ghcr.io/home-assistant/base:latest
FROM --platform=$BUILDPLATFORM golang:1.26-alpine@sha256:3082400e369fa24d5fc60bca20edab3f6d604e0c5a690ec66b295eff4dd87ade AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go compatibility.json ./
COPY web/ ./web/
ARG TARGETARCH
ARG BUILD_VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-s -w -X main.version=${BUILD_VERSION}" -o /out/bridge .

# Build with --target standalone for ordinary Docker. The final stage remains
# the Supervisor app so existing Home Assistant builds keep their entrypoint.
FROM alpine:3.24 AS standalone
# Keep the base distribution's current trusted CA certificates.
# hadolint ignore=DL3018
RUN apk add --no-cache ca-certificates \
    && addgroup -g 10001 bridge \
    && adduser -D -H -u 10001 -G bridge bridge \
    && mkdir -p /data /ssl && chown bridge:bridge /data
ARG BUILD_VERSION=dev
LABEL org.opencontainers.image.title="Beszel Bridge" \
    org.opencontainers.image.version="${BUILD_VERSION}" \
    org.opencontainers.image.source="https://github.com/vineetchoudhary/home-assistant-beszel-agent"
COPY --from=builder /out/bridge /usr/local/bin/bridge
ENV BESZEL_BRIDGE_WEB_MODE=standalone
USER 10001:10001
WORKDIR /data
VOLUME ["/data"]
EXPOSE 8099
HEALTHCHECK --interval=60s --timeout=5s --start-period=10s CMD ["/usr/local/bin/bridge", "health"]
ENTRYPOINT ["/usr/local/bin/bridge"]
CMD ["run"]

FROM $BUILD_FROM AS app
ARG BUILD_VERSION=dev
LABEL io.hass.version="${BUILD_VERSION}" \
    io.hass.type="app" \
    org.opencontainers.image.version="${BUILD_VERSION}" \
    org.opencontainers.image.source="https://github.com/vineetchoudhary/home-assistant-beszel-agent"
COPY --from=builder /out/bridge /usr/local/bin/bridge
COPY run.sh /run.sh
RUN chmod +x /run.sh
HEALTHCHECK --interval=60s --timeout=5s --start-period=10s CMD ["/usr/local/bin/bridge", "health"]
CMD ["/run.sh"]
