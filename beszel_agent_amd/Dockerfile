# Publishing passes BUILD_FROM. A local Supervisor build relies on this default.
ARG BUILD_FROM=ghcr.io/home-assistant/base:latest
FROM $BUILD_FROM

# Set shell
SHELL ["/bin/sh", "-o", "pipefail", "-c"]

# Copy configuration and run script
COPY beszel_version beszel_sha256 /tmp/
COPY run.sh /
COPY healthcheck-http.sh /

# Install Beszel Agent with AMD GPU and S.M.A.R.T. support
# hadolint ignore=DL3018
RUN set -eu && \
    # AMD GPU stats come from sysfs, so no vendor tooling is needed. libdrm carries
    # amdgpu.ids, which the agent reads to turn PCI ids into readable GPU names.
    apk add --no-cache libdrm smartmontools busybox-extras && \
    # nvtop only lives in edge/testing. Its aarch64 build links libqcnpuperf,
    # which is published in edge/community.
    apk add --no-cache -X https://dl-cdn.alpinelinux.org/alpine/edge/testing \
        -X https://dl-cdn.alpinelinux.org/alpine/edge/community nvtop && \
    echo "[INFO] Installed libdrm (amdgpu.ids) and nvtop for GPU monitoring" && \
    echo "[INFO] Installed smartmontools for S.M.A.R.T. monitoring" && \
    echo "[INFO] Installed busybox-extras for watchdog health endpoint" && \
    \
    # Extract upstream Beszel version
    BESZEL_VERSION=$(tr -d '[:space:]' < /tmp/beszel_version) && \
    if [ -z "${BESZEL_VERSION}" ]; then \
        echo "[ERROR] Failed to extract version from beszel_version" && exit 1; \
    fi && \
    echo "[INFO] Installing Beszel Agent version: ${BESZEL_VERSION}" && \
    \
    # Detect architecture
    ARCH=$(uname -m) && \
    case "$ARCH" in \
        x86_64) BESZEL_ARCH="amd64" ;; \
        aarch64) BESZEL_ARCH="arm64" ;; \
        *) echo "[ERROR] Unsupported architecture: $ARCH" && exit 1 ;; \
    esac && \
    echo "[INFO] Detected architecture: ${ARCH} -> ${BESZEL_ARCH}" && \
    \
    # Download and install Beszel Agent with retries
    BESZEL_ASSET="beszel-agent_linux_${BESZEL_ARCH}.tar.gz" && \
    DOWNLOAD_URL="https://github.com/henrygd/beszel/releases/download/v${BESZEL_VERSION}/${BESZEL_ASSET}" && \
    echo "[INFO] Downloading from: ${DOWNLOAD_URL}" && \
    for i in 1 2 3; do \
        if curl --fail --location --silent --show-error --connect-timeout 30 --max-time 120 \
            --output /tmp/beszel-agent.tar.gz "${DOWNLOAD_URL}"; then \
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
    echo "${BESZEL_SHA256}  /tmp/beszel-agent.tar.gz" > /tmp/beszel.sha256 && \
    if ! sha256sum -c /tmp/beszel.sha256; then \
        echo "[ERROR] Checksum mismatch for ${BESZEL_ASSET}" && exit 1; \
    fi && \
    \
    # Extract and install
    tar -xzf /tmp/beszel-agent.tar.gz -C /tmp beszel-agent && \
    if [ ! -f /tmp/beszel-agent ]; then \
        echo "[ERROR] beszel-agent binary not found after extraction" && exit 1; \
    fi && \
    mv /tmp/beszel-agent /usr/local/bin/agent && \
    chmod +x /usr/local/bin/agent /run.sh /healthcheck-http.sh && \
    \
    # Cleanup
    rm -f /tmp/beszel-agent.tar.gz /tmp/beszel.sha256 /tmp/beszel_version /tmp/beszel_sha256 && \
    echo "[INFO] Beszel Agent installed successfully with AMD GPU and S.M.A.R.T. support"

# Run the agent
CMD ["/run.sh"]
