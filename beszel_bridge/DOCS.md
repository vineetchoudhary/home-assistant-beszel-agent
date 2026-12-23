# Beszel Bridge

Import Beszel Hub readings into Home Assistant as MQTT devices and entities.

[Settings reference](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_bridge/CONFIGURATION.md) · [Docker setup](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_bridge/DOCKER.md) · [Dashboard templates](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/docs/dashboards/beszel/SETUP.md)

## Requirements

- Home Assistant **2026.10.1 or newer** on **amd64** or **aarch64**. Protection mode can stay enabled.
- A local or remote Beszel Hub and an MQTT broker connected to Home Assistant's MQTT integration.

Run one Bridge for each Hub and broker pair. The Bridge uses the Hub's existing Agents.

## Setup

### 1. Share systems with the Bridge account

1. As a Hub superuser, open the Hub's `/_/` admin panel. Keep any base path, for example `/beszel/_/`.
2. In **users**, create a regular account with an email, password and **readonly** role.
3. In **systems**, open each server's **users** picker. Add the Bridge account alongside the existing users, choose **Set selection** and save.

![Share a server with the read-only Bridge account](https://raw.githubusercontent.com/vineetchoudhary/home-assistant-beszel-agent/main/docs/screenshots/beszel-bridge/hub-system-sharing.webp)

### 2. Connect the Bridge

1. [Add the repository](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/docs/INSTALLATION.md#1-add-the-repository), install and start **Beszel Bridge**, then select **Open Web UI**.
2. Enter the direct Hub URL, such as `http://192.168.1.100:8090`, and the new account's email and password. Include any base path. The URL must be reachable from the app. Home Assistant Ingress URLs cannot be used.
3. Choose **Use Home Assistant broker** for the MQTT broker app, or **Enter broker details** for another broker.
4. Keep **Essentials** for basic monitoring, then choose **Test connections** and **Connect**.

Manage settings in the web interface. Home Assistant handles sign-in through Ingress. Settings apply without a restart. Leave saved passwords blank to keep them.

![Bridge settings with Hub credentials, manual MQTT and a monitoring profile](https://raw.githubusercontent.com/vineetchoudhary/home-assistant-beszel-agent/main/docs/screenshots/beszel-bridge/web-settings.webp)

### 3. Check readings

On **Bridge**, confirm both connections and your systems. Select **Edit** to change a system's profile or exclude components. Use **Check reading status** to see why a reading is missing.

In Home Assistant, open **Settings > Devices & services > MQTT**. The first sync creates a Bridge device and one device per selected server. Follow [dashboard setup](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/docs/dashboards/beszel/SETUP.md) to display their readings.

![Bridge and system devices in Home Assistant](https://raw.githubusercontent.com/vineetchoudhary/home-assistant-beszel-agent/main/docs/screenshots/beszel-bridge/06-mqtt-devices.webp)

## Troubleshooting

| Problem | Check |
| --- | --- |
| Hub login fails or systems are missing | Direct URL and base path, account password, system sharing and Bridge filters. |
| MQTT is offline or no devices appear | Broker address, credentials and TLS. Home Assistant must use the same broker and discovery prefix. |
| A reading is unavailable or absent | **Check reading status** explains source availability. Enable [optional entities](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_bridge/CONFIGURATION.md#entity-options-and-history) for details you need in HA. |
| Readings are unavailable while the Hub shows live data | Synchronize the clocks of the Hub and Home Assistant. **Check reading status** reports a clock difference. |
| Optional entity enabling or retention fails | Check the app log for a Home Assistant API error. |
| App is running but the Bridge is waiting | Watchdog checks process liveness. Use connection status, the app log and **Download diagnostics** to investigate upstream errors. |

## Upgrades, backups and removal

On upgrade, the Bridge imports existing options once and preserves entity IDs. Back up all app data to retain credentials, settings and discovery ownership.

Before uninstalling, open **Settings > Advanced > Troubleshooting and maintenance** and select **Remove Bridge discovery**. The action pauses monitoring and keeps recorded history. Use **Resume monitoring** to rediscover the selected entities. For a Hub or broker change, see [connection changes](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_bridge/CONFIGURATION.md#connection-changes-and-cleanup).
