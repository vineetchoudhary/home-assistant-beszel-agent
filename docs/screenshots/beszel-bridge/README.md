# Documentation screenshots

Bridge web captures were taken on **16 November 2026** with `/Applications/Google Chrome for Testing.app` (**157.0.8103.78**) against Hub/Agent **0.21.2** and Mosquitto. The isolated Docker lab simulates Ingress. **Storage demo (sample data)** uses the [expanded hardware fixture](../../../beszel_bridge/testdata/expanded/monitoring.json).

Desktop captures use a **1280 × 800** viewport, with full-page forms. The mobile capture uses **390 × 844**. Browser PNGs were scaled from 2× to 1× and encoded as WebP; their content was not edited. Passwords and tokens are absent.

| Captures | Content |
| --- | --- |
| [Light overview](web-overview-light.webp), [dark overview](web-overview-dark.webp), [mobile overview](web-overview-mobile.webp) | Connected Hub/broker and monitored systems. The mobile capture predates the Systems table layout fix. |
| [Settings](web-settings.webp) | Saved Hub account, manual MQTT connection and default profile. The lab uses Full monitoring; new installs use Essentials. |
| [Per-system options](web-system-settings.webp) | Profile inheritance and discovered-component selection. |
| [Reading explanation](web-reading-status.webp) | Sample GPU power, source freshness and default-disabled HA entity guidance. |
| [Docker setup](web-docker-setup.webp) | Actual standalone development build, manual broker fields and Essentials. Example addresses were entered without saving or connecting. |

The existing Home Assistant captures below use **2026.10.1**, a live Agent and controlled hardware examples. Dashboard captures use Hub **0.21.1** and predate the readable-size template updates.

| Captures | Content |
| --- | --- |
| `hub-readonly-account.webp`, `hub-system-sharing.webp` | Creating and sharing access with the Bridge account. |
| `03-mqtt-broker.webp` through `08-copy-entity-id.webp` | MQTT setup, devices and entity IDs. |
| `09-dashboard-settings.webp` through `16-detail-enabled.webp` | Dashboard import, SMART metadata and optional-entity enabling. |
| `overview-*`, `detail-*`, `storage-*` | HA dashboards; desktop width 1280, mobile viewport 390 × 844. |

Reproduce captures with [Testing: setup screenshots](../../TESTING.md#setup-screenshots). They do not establish native Supervisor installation or physical SMART/GPU support.
