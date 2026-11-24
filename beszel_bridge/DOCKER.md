# Beszel Bridge on Docker

Use the standalone Bridge with Home Assistant Container or another Docker host. You need Docker Compose, a Beszel Hub and an MQTT broker connected to Home Assistant. Run one Bridge for each Hub and broker pair.

## Install

The supplied [compose.yaml](compose.yaml) builds the standalone image and uses `bridge_data` for persistent data.

```sh
git clone https://github.com/vineetchoudhary/home-assistant-beszel-agent.git
cd home-assistant-beszel-agent/beszel_bridge
mkdir -m 700 secrets
openssl rand -base64 24 > secrets/web_password
chmod 444 secrets/web_password
cat secrets/web_password
docker compose up -d --build
```

Save the generated password. The private directory protects it on the host and the mounted file is readable by the container's user.

Open [http://localhost:8099](http://localhost:8099) and sign in as **admin** with that password.

1. Enter the direct Hub URL and the email/password of the [account with shared systems](DOCS.md#1-share-systems-with-the-bridge-account).
2. Enter the MQTT host, port, credentials and TLS choice. Use the same broker as Home Assistant.
3. Keep **Essentials**, then select **Test connections** and **Connect**.

![Standalone setup with manual MQTT broker details](../docs/screenshots/beszel-bridge/web-docker-setup.webp)

Use addresses reachable from the container. Containers on the same Docker network can use service names. For private CAs, add a read-only `./ssl:/ssl:ro` mount and enter `/ssl/<file>.pem` in the [settings reference](CONFIGURATION.md#certificates-and-saved-credentials).

## Login and network

| Compose setting | Default | Purpose |
| --- | --- | --- |
| `BRIDGE_BIND` | `127.0.0.1` | Set in `.env`. Use the host's LAN IP to allow LAN access. |
| `BRIDGE_PORT` | `8099` | Published host port, set in `.env`. |
| `BRIDGE_WEB_USERNAME` | `admin` | Login username, set in `.env`. |
| `secrets/web_password` | Required | Login password, 12–1024 bytes. |

Other Docker managers can set `BESZEL_BRIDGE_WEB_USERNAME` and either `BESZEL_BRIDGE_WEB_PASSWORD_FILE` or `BESZEL_BRIDGE_WEB_PASSWORD`. Recreate the container after changing login settings.

Use HTTPS for network access. A reverse proxy should serve the Bridge at `/`, forward `Host` and `X-Forwarded-Proto`, and keep its connection to the Bridge private.

## Optional Home Assistant API

For bulk-enabling existing optional entities or applying history retention, set a direct HA URL and an administrator's long-lived access token under **Settings > Advanced > Home Assistant API (optional)**. [API settings](CONFIGURATION.md#home-assistant-api-optional)

## Update and troubleshoot

- Back up `bridge_data` to preserve settings and MQTT ownership. For a bind mount, give the directory to UID/GID `10001:10001`.
- After updating the checkout, run `docker compose up -d --build`. Keep the data volume.
- For a [published standalone release](../docs/RELEASE.md#bridge-release-checks), use `ghcr.io/vineetchoudhary/beszel-bridge:<version>` as `image:` in Compose. Remove the `build:` block and run `docker compose up -d`.
- Check `docker compose logs --tail=100 bridge` and `docker compose exec bridge bridge status`. The container health check reports process liveness.
- Before uninstalling, use [Remove Bridge discovery](CONFIGURATION.md#connection-changes-and-cleanup).
