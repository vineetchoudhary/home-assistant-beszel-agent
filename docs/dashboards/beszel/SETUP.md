# Beszel dashboard setup

Complete [Bridge setup](../../../beszel_bridge/DOCS.md) on Home Assistant OS or use the [Docker Bridge](../../../beszel_bridge/DOCKER.md). Confirm that the Bridge and server devices appear under **Settings > Devices & services > MQTT**.

| Template | Bridge profile to start with |
| --- | --- |
| [Server overview](server-overview.yaml) | Essentials |
| [Server detail](server-detail.yaml) | Essentials |
| [Storage and SMART](storage-health.yaml) | Storage, with SMART readings reported by the Agent |

All templates use standard Home Assistant cards. Keep relevant readings as separate entities when using detail grouping.

## Import a template

1. Open each needed sensor under **Settings > Devices & services > MQTT**. Open its **Settings** cog and copy the complete **Entity ID**. Get connection diagnostics from the Bridge device.
2. Go to **Settings > Dashboards > Add dashboard > New dashboard from scratch**. Enter a title and URL path, then choose **Create**.
3. Open the dashboard and choose **Edit dashboard > ⋮ > Raw configuration editor**. Take control of the dashboard if prompted.
4. Paste one template. Replace every `sensor.beszel_server_…`, `binary_sensor.beszel_server_…`, `sensor.beszel_bridge_…` and `binary_sensor.beszel_bridge_…` placeholder with your entity IDs. Replace `BESZEL_HUB_URL` in the detail template with your Hub's web address.
5. Remove rows/cards for readings your system lacks. Choose **Save**, then **Done** and check the readings.

![Copy the entity ID from a sensor's Settings](../../screenshots/beszel-bridge/08-copy-entity-id.webp)

![Raw editor with matching entity IDs](../../screenshots/beszel-bridge/12-dashboard-yaml.webp)

To combine templates, put their view entries in one `views:` list. For more servers or disks, duplicate their cards and use the new entity IDs. Use the `_readable` size entities for display and numeric originals for graphs.

## Missing readings

- **Disabled readings:** Open the device's **+N disabled entities** list, select the reading and choose **Settings > Enable**. Diagnostics have a separate list. To enable optional readings in bulk, see [entity options](../../../beszel_bridge/CONFIGURATION.md#entity-options-and-history).
- **Unavailable readings:** Use **Check reading status** in the Bridge. Check profile selection, component filters and whether the Hub reports the reading.
- **Overlapping filesystems:** Exclude duplicate mounts from [combined disk totals](../../../beszel_bridge/CONFIGURATION.md#combined-disk-totals).
- **Empty graphs:** Home Assistant history starts when the entity receives readings. Use the Hub for older data.

## Example layouts

Screens captured in Home Assistant with [sample hardware data](../../screenshots/beszel-bridge/README.md).

| Server overview | Server detail | Storage and SMART |
| --- | --- | --- |
| [Desktop](../../screenshots/beszel-bridge/overview-desktop.webp) · [Mobile](../../screenshots/beszel-bridge/overview-mobile.webp) | [Desktop](../../screenshots/beszel-bridge/detail-desktop.webp) · [Mobile](../../screenshots/beszel-bridge/detail-mobile.webp) | [Desktop](../../screenshots/beszel-bridge/storage-desktop.webp) · [Mobile](../../screenshots/beszel-bridge/storage-mobile.webp) |
