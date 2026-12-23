# Publishing passes BUILD_FROM. A local Supervisor build relies on this default.
ARG BUILD_FROM=ghcr.io/home-assistant/base:latest
FROM $BUILD_FROM

SHELL ["/bin/bash", "-o", "pipefail", "-c"]

COPY beszel_version beszel_sha256 /tmp/
COPY run.sh /
COPY ingress.conf /etc/nginx/ingress.conf.template

# hadolint ignore=DL3018
RUN set -euo pipefail && \
    apk add --no-cache nginx && \
    rm -f /etc/nginx/http.d/default.conf && \
    echo "[INFO] Installed nginx for Home Assistant Ingress support" && \
    BESZEL_VERSION=$(tr -d '[:space:]' < /tmp/beszel_version) && \
    if [ -z "${BESZEL_VERSION}" ]; then \
        echo "[ERROR] Failed to extract version from beszel_version" && exit 1; \
    fi && \
    echo "[INFO] Installing Beszel Hub version: ${BESZEL_VERSION}" && \
    ARCH=$(uname -m) && \
    case "$ARCH" in \
        x86_64) BESZEL_ARCH="amd64" ;; \
        aarch64) BESZEL_ARCH="arm64" ;; \
        *) echo "[ERROR] Unsupported architecture: $ARCH" && exit 1 ;; \
    esac && \
    echo "[INFO] Detected architecture: ${ARCH} -> ${BESZEL_ARCH}" && \
    BESZEL_ASSET="beszel_linux_${BESZEL_ARCH}.tar.gz" && \
    DOWNLOAD_URL="https://github.com/henrygd/beszel/releases/download/v${BESZEL_VERSION}/${BESZEL_ASSET}" && \
    echo "[INFO] Downloading from: ${DOWNLOAD_URL}" && \
    for i in 1 2 3; do \
        if curl --fail --location --silent --show-error --connect-timeout 30 --max-time 120 \
            --output /tmp/beszel-hub.tar.gz "${DOWNLOAD_URL}"; then \
            break; \
        elif [ "$i" -eq 3 ]; then \
            echo "[ERROR] Failed to download after 3 attempts" && exit 1; \
        else \
            echo "[WARN] Download attempt $i failed, retrying..." && sleep 2; \
        fi; \
    done && \
    # Install only the asset whose digest is pinned in beszel_sha256
    BESZEL_SHA256=$(awk -v asset="${BESZEL_ASSET}" '$2 == asset { print $1 }' /tmp/beszel_sha256) && \
    if [ -z "${BESZEL_SHA256}" ]; then \
        echo "[ERROR] beszel_sha256 has no digest for ${BESZEL_ASSET}" && exit 1; \
    fi && \
    echo "${BESZEL_SHA256}  /tmp/beszel-hub.tar.gz" > /tmp/beszel.sha256 && \
    if ! sha256sum -c /tmp/beszel.sha256; then \
        echo "[ERROR] Checksum mismatch for ${BESZEL_ASSET}" && exit 1; \
    fi && \
    tar -xzf /tmp/beszel-hub.tar.gz -C /tmp beszel && \
    if [ ! -f /tmp/beszel ]; then \
        echo "[ERROR] beszel binary not found after extraction" && exit 1; \
    fi && \
    mv /tmp/beszel /usr/local/bin/beszel && \
    chmod +x /usr/local/bin/beszel /run.sh && \
    rm -f /tmp/beszel-hub.tar.gz /tmp/beszel.sha256 /tmp/beszel_version /tmp/beszel_sha256 && \
    echo "[INFO] Beszel Hub installed successfully"

CMD ["/run.sh"]
