# Beszel Bridge on Docker

Run the Bridge on any Docker host, including alongside Home Assistant Container. Supervisor is not required. The same Beszel-style interface manages Hub and MQTT connections, profiles, filters and reading explanations.

You need a Beszel Hub, an account with access to its systems, an MQTT broker, and Home Assistant's MQTT integration connected to that broker. Run only one Bridge for a given Hub and MQTT broker.

## Install with Compose

Build from this checkout. The standalone registry image will be available after a release publishes it.

```sh
git clone https://github.com/vineetchoudhary/home-assistant-beszel-agent.git
cd home-assistant-beszel-agent/beszel_bridge
mkdir -m 700 secrets
openssl rand -base64 24 > secrets/web_password
chmod 444 secrets/web_password
cat secrets/web_password
docker compose up -d --build
```

Save the generated password in your password manager. The private `secrets` directory protects the file on the host; its file permissions allow the container's unprivileged account to read the mounted secret. Use a password of at least 12 characters if replacing it yourself. The secret and `.env` are excluded from Git and the Docker build context.

Open **http://localhost:8099**, sign in as **admin** with that password, and open **Settings**:

1. Enter the direct Hub URL and a normal Hub account's email/password. Share the desired systems with that account as described in [Bridge setup](DOCS.md#1-share-systems-with-the-bridge-account).
2. Enter the MQTT broker address, port and credentials. Home Assistant must use the same broker.
3. Choose **Test connections**, then **Connect**. Choose a monitoring profile under **Readings**. Use **Edit** beside a system for individual choices.

Use addresses reachable from inside the container. `localhost` refers to the Bridge itself. For services on a shared Docker network, use their service names and container ports. For a host or another machine, use its reachable LAN/VPN address. Custom CA certificates can be mounted read-only under `/ssl`; enter their `/ssl/<file>.pem` paths in the interface. TLS certificates are always verified.

The Compose file listens only on the Docker host's loopback address. For another local port, add `BRIDGE_PORT=8100` to `.env`. To access it through your LAN, set `BRIDGE_BIND` to the host's LAN address; use HTTPS at a reverse proxy when sending credentials across a network. Keep the proxy on a private network to the Bridge, forward `Host` and `X-Forwarded-Proto`, and proxy the interface at `/`. Login sessions expire after 12 hours and are invalidated by a Bridge restart or sign-out.

Only bootstrap login stays outside the interface:

| Setting | Default | Purpose |
| --- | --- | --- |
| `BRIDGE_PORT` | `8099` | Published host port in Compose |
| `BRIDGE_BIND` | `127.0.0.1` | Published host address in Compose |
| `BRIDGE_WEB_USERNAME` | `admin` | Compose login username |
| `secrets/web_password` | Required | Compose login password file |

For other Docker managers, set `BESZEL_BRIDGE_WEB_USERNAME` and `BESZEL_BRIDGE_WEB_PASSWORD_FILE` directly. `BESZEL_BRIDGE_WEB_PASSWORD` is also supported when a mounted secret is unavailable. Set only one password source. Changing the bootstrap login requires recreating the container; Hub, MQTT and monitoring settings apply directly from the interface.

## Optional Home Assistant API access

MQTT discovery and readings work without direct API access. To enable **existing** integration-disabled optional entities or apply **Bridge history retention**, enter the direct Home Assistant URL and an administrator's long-lived access token under **Settings > Advanced > Home Assistant API (optional)**. Create a token in your Home Assistant profile. The connection test reads the entity registry without changing it.

The token is stored in the private `/data/bridge-settings.json` file and is never returned by the settings or diagnostic APIs. Blank secret fields preserve saved values. To disconnect API access, clear the URL and CA file and select **Clear saved Home Assistant token**. Explicit user-disabled entities remain disabled. A positive history limit deletes only older states for selected, owned Bridge entities; `0` uses Home Assistant's normal retention.

## Storage and image

The `bridge_data` volume contains connection secrets, selections, pause state and the MQTT ownership manifest. Preserve and back up the complete volume to keep entity identities and cleanup ownership. New volumes are initialized for UID/GID **10001**. For a bind mount, create a private directory owned by `10001:10001` before starting. Do not share a data directory between running Bridges.

The standalone image runs as UID/GID 10001, supports a read-only root filesystem and needs no privileged mode, host networking or Docker socket. Its health check verifies that the process responds even during Hub/broker outages; connection readiness is shown in the interface and `docker compose exec bridge bridge status`.

```sh
docker build --target standalone -t beszel-bridge:local ./beszel_bridge
```

Run that build command from the repository root. The default Dockerfile target remains the Home Assistant app. Both targets support `linux/amd64` and `linux/arm64`.

The release workflow publishes standalone tags to **ghcr.io/vineetchoudhary/beszel-bridge** at the Bridge's version and `latest`. They are separate from the Supervisor image **ghcr.io/vineetchoudhary/home-assistant-beszel-bridge**. Selecting `all-except-bridge` publishes neither Bridge image. This change prepares publication; it does not publish an image by itself.
