# Architecture

Agents collect host metrics. The Hub stores and displays them. The Bridge publishes selected Hub readings to Home Assistant over MQTT.

| App | Runtime | Ports and storage |
| --- | --- | --- |
| Agent | Bashio startup, Beszel and HTTP health helper | Agent `45876`, Watchdog `45877`, persistent app data |
| Hub | Beszel server and Nginx Ingress proxy | API/UI/Watchdog `8090`, Ingress `8099`, database and keys in app data |
| Bridge | Go collector, MQTT publisher and embedded web UI | UI and liveness `8099`, private settings and ownership manifest in `/data` |

Agent and Hub images use Alpine. NVIDIA uses Debian for NVIDIA tooling. Intel is amd64-only. See [app variants](APPS.md).

## Bridge

- The Hub's public SSH key identifies a Bridge namespace. Hub system IDs and source component IDs identify devices and entities. Containers are identified by name, because their Docker ID changes with each image update. Identities from earlier versions are kept.
- The collector limits concurrent Hub API requests to four. Partial inventories preserve discovery. Confirmed missing systems/components get five minutes of grace before removal.
- MQTT retains discovery and availability. Fresh readings and attributes are published without retention. Change-only publishing refreshes unchanged readings before expiry. Reconnects and HA birth messages force a fresh sync.
- Profiles, system rules and component filters select readings. Grouping replaces detail discovery only after publishing a fresh summary. It preserves the summary ID.
- Optional entity enabling and history retention use exact owned MQTT IDs via the Supervisor or direct Core API. History cleanup uses `recorder.purge_entities`. [Settings reference](../beszel_bridge/CONFIGURATION.md)
- Separate liveness and collector status let the web interface stay available during upstream outages. The HA app authenticates UI access through Ingress. Docker uses expiring login sessions. [Security](SECURITY.md)
- Managed settings import once from legacy options. Serialized writes check revisions. Connection changes restart collection. Other settings apply between polls without a new MQTT session. The ownership manifest is persisted before retained discovery is sent and once after a batch of removals. It follows the configured broker, so entity IDs survive a broker change.

Hub backups stop the server for SQLite consistency. Bridge backups keep settings, pause state and discovery ownership. [Hub backup](../beszel_hub/DOCS.md#ports-and-backups) · [Bridge backup](../beszel_bridge/CONFIGURATION.md#reading-formats-and-backups)
