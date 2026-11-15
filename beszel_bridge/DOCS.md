# Beszel Bridge

For Docker without Supervisor, see the [standalone Docker setup](DOCKER.md). The instructions below cover the Home Assistant app.

Bring readings from a local or remote Beszel Hub into Home Assistant as MQTT devices and entities.

## Requirements

- Home Assistant **2026.10.1 or newer** and a Beszel Hub.
- An MQTT broker connected to Home Assistant's MQTT integration.
- A dedicated Hub account with a password and shared systems, preferably with the `readonly` role. Superuser credentials, Agent tokens, OAuth-only accounts and interactive MFA are unsupported.

Supports 64-bit Intel/AMD (**amd64**) and ARM (**aarch64**) with Protection mode enabled. Use one Bridge per Hub per Home Assistant installation. No Agent changes or HACS components are needed.

## Setup

[Add this repository](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/docs/INSTALLATION.md#1-add-the-repository), then open **Settings > Apps > Install app**, choose **Beszel Bridge** and select **Install**.

### 1. Share systems with the Bridge account

Open the Hub's `/_/` admin panel, including any base path, and sign in as a superuser. Create a normal account in **users** with an email, password, name and **readonly** role.

![Create a readonly Hub account](https://raw.githubusercontent.com/vineetchoudhary/home-assistant-beszel-agent/main/docs/screenshots/beszel-bridge/hub-readonly-account.webp)

In **systems**, open each server's **users** picker and add the new account without removing the owner. Choose **Set selection** and save. Use this normal account in the Bridge, keeping the superuser account for administration.

![Share a server with the Bridge account](https://raw.githubusercontent.com/vineetchoudhary/home-assistant-beszel-agent/main/docs/screenshots/beszel-bridge/hub-system-sharing.webp)

### 2. Connect Home Assistant to MQTT

Skip this if Home Assistant already uses your broker. Otherwise, open **Settings > Devices & services > Add integration**, search for **MQTT** and enter your broker's address, port and credentials. Match its TLS settings, then finish setup.

![MQTT broker settings](https://raw.githubusercontent.com/vineetchoudhary/home-assistant-beszel-agent/main/docs/screenshots/beszel-bridge/03-mqtt-broker.webp)

![MQTT credentials and other settings](https://raw.githubusercontent.com/vineetchoudhary/home-assistant-beszel-agent/main/docs/screenshots/beszel-bridge/04-mqtt-credentials.webp)

The example uses a local test broker. Enter your broker's own address and credentials; expand **Other settings** for certificate options.

### 3. Open the Bridge interface

Start the app, then select **Open Web UI**. The interface opens through Home Assistant Ingress, including before the Hub or MQTT connection is configured. There is no extra host port or separate Bridge login. The interface follows the official Beszel colors, typography, top navigation and light/dark themes. The app's **Configuration** tab has no Bridge settings.

In **Settings**, enter the direct Hub URL, dedicated account email and password. For a Hub running as a Home Assistant app, use Home Assistant's IP and published Hub port, such as `http://192.168.1.100:8090`. For a remote Hub, use its reachable LAN, VPN or HTTPS address, such as `https://monitoring.example.com/beszel`. Include any base path. Ingress URLs and `localhost` do not point to the Hub from the Bridge.

If the Hub's published port is disabled, use its [internal app hostname](https://contributors.home-assistant.io/apps/guides/communication/#the-internal-network) with port `8090`. Disable the Hub's Watchdog if removing the published port it checks.

Choose **Use Home Assistant broker** for MQTT to use the installed broker app's credentials. Choose **Enter broker details** for another broker, then enter its host, port, credentials and TLS settings. Use the same broker and discovery prefix as Home Assistant.

For private certificate authorities, copy PEM certificates into `/ssl` and enter the certificate paths under **Advanced > Certificates and saved credentials**. Leave them blank for system trust. Certificate and hostname verification remain enabled. **Test connections** checks the current form without saving or publishing MQTT messages. Blank password fields keep saved passwords. Use **Clear saved MQTT password** when switching to an anonymous broker.

Select **Connect**. Settings apply without restarting the app. Invalid settings show a message beside the field, and Advanced opens automatically when needed. Your unsaved entries stay in the form. The interface remains available during Hub and broker outages.

### 4. Choose monitoring and check devices

New installations use **Essentials**. Open **Settings > Readings** to choose a default profile. Open **Bridge > Edit** for per-system overrides and component selection. Use **Check reading status** for source availability and explanations.

After a successful sync, open **Settings > Devices & services > MQTT**. You should see a Bridge device and one device per selected server.

The **Bridge** page shows your two connections and systems. **Settings** contains the Hub account, MQTT connection and one monitoring profile selector. Certificates, fine filters, history and maintenance stay collapsed under **Advanced**. Colors, typography and light/dark themes follow the official Beszel interface.

![Bridge and server devices in MQTT](https://raw.githubusercontent.com/vineetchoudhary/home-assistant-beszel-agent/main/docs/screenshots/beszel-bridge/06-mqtt-devices.webp)

Use the [dashboard setup guide](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/docs/dashboards/beszel/SETUP.md#add-a-dashboard) to display these readings.

## Profiles, filters and settings

### Monitoring profiles

| Profile | Selection |
| --- | --- |
| Essentials | CPU usage, memory, filesystems, receive/transmit rates, uptime, readable uptime and sample time. |
| Storage | Essentials plus disk I/O, swap, SMART overview and storage pools. |
| Network | Essentials plus network interfaces, traffic totals, Wi-Fi and network monitors. |
| Full monitoring | All supported metric families, including optional detailed entities. |
| Custom | Selected families and/or individual original readings. An empty Custom selection publishes only status and diagnostics. |

System status, connectivity and Bridge diagnostics are always included. Profile selection does not enable optional Home Assistant entities by itself. Readable companions follow their original metric selection.

For an existing installation, the first start imports all legacy options into private `/data/bridge-settings.json`. An existing metric selection becomes Custom, and an empty legacy selection becomes Full monitoring. Existing system selection, grouping, entity IDs, credentials and other settings are preserved. Future restarts use the managed file, including when Supervisor rewrites `options.json`. Include the app's data in Home Assistant backups. Settings files contain credentials and use owner-only permissions. Stored passwords are never returned by the web settings API.

### Finer filters and overrides

In **Bridge > Edit**, choose whether to monitor that system and select a profile or inherit the default. An explicit Enabled or Excluded choice overrides the legacy global system ID lists. Group SMART, containers and services independently, globally or per system.

Component filters match source names or component IDs. Enter one include/exclude pattern per line. `*` matches any characters, including separators, and `?` matches one character. Matching is case sensitive. Empty includes allow every component, and exclusions win. Examples include `veth*` for temporary network interfaces, `/dev/disk*` for disks, and `backup-*` for containers. Discovered components also have exact exclusion checkboxes.

Each per-system family filter replaces the default filter for that family. Removing the override restores inheritance. An explicit filter with both lists empty allows every component of that family. Filters remove this Bridge's matching MQTT discovery at the next successful sync. Selecting the component again rediscovers it using the same source identity. Display filters do not remove filesystems from combined totals. Use **Advanced > Combined disk totals** for that separate purpose.

### Advanced settings

| Setting | Default | Purpose |
| --- | --- | --- |
| Publish only changed readings | On | Skip repeated readings and timestamp-only attribute changes, while refreshing valid unchanged states periodically. |
| Poll interval | 30 seconds | Between 15 and 300 seconds. |
| Sample freshness limit | Automatic (`0`) | Uses at least 180 seconds or three poll intervals. Explicit values must meet that minimum and be at most 86400 seconds. |
| Detail freshness limit | 172800 seconds | 48 hours for slower SMART, pool details and package inventory. Range 3600 to 31536000 seconds. |
| History retention | `0` | Keep Home Assistant's retention. A positive value from 1 to 365 removes older states for selected Bridge entities daily. This deletion cannot be undone. |
| Include/exclude system IDs | Empty | Legacy global selection lists. Empty includes select every accessible system. Exclusions take priority unless a per-system override is set. |
| Combined disk exclusions | Empty | System/filesystem source keys to omit from combined capacity-weighted totals. Individual filesystem entities stay available. |
| Discovery prefix | `homeassistant` | Match Home Assistant's MQTT discovery prefix. Changes may require removing previous discovery. |
| Home Assistant status topic | `homeassistant/status` | Match Home Assistant's MQTT birth topic, without wildcards. |

**Enable optional entities** is under **Advanced > Entity options and history** and defaults off. **Pause monitoring**, **Resume monitoring**, **Remove Bridge discovery** and **Download diagnostics** are under Advanced. Settings apply using **Save changes**, without restarting the app. Maintenance actions apply immediately to the saved settings. Saving while paused keeps monitoring paused until you choose Resume.

## Readings and history

| Metric key | Reading |
| --- | --- |
| `cpu_usage` | CPU usage, percent. |
| `memory_usage` | Memory usage, percent. |
| `disk_usage` | Primary disk usage, percent. |
| `temperature` | Highest observed sensor temperature, °C. Appears only after a real sensor is reported. |
| `network_receive` | Receive rate, bytes per second (`B/s`). |
| `network_transmit` | Transmit rate, bytes per second (`B/s`). |
| `uptime` | Uptime, seconds. |
| `last_sample` | Source sample timestamp. |

These original keys and identities remain supported. Selecting a family includes its corresponding original readings. Selecting only an original key retains its narrow selection.

### Metric families

| Family selector | Readings and metadata |
| --- | --- |
| `cpu` | Overall/per-core usage, user/system/I/O wait/steal/idle/IRQ/soft IRQ/nice percentages, 1/5/15-minute load averages and native 10-minute usage peak. |
| `memory` | Usage percentage, total/used/free bytes, buffer/cache, ZFS ARC and native 10-minute peak used memory. Free is total minus used, rather than the OS's raw free-memory counter. |
| `swap` | Total/used/free bytes and usage percentage when capacity is positive. |
| `filesystems` | Primary and extra filesystem capacity/used/free bytes and usage percentage, plus combined capacity/used/free/usage. |
| `disk_io` | Primary/extra filesystem read/write rates and cumulative byte counters, read/write time factors, utilization, read/write latency, weighted I/O and native 10-minute peaks. |
| `network` | Aggregate receive/transmit and combined bandwidth, native 10-minute peaks, each interface's receive/transmit rates and cumulative byte counters. |
| `temperatures` | Highest observed temperature and every named temperature sensor, including GPU sensors reported in the temperature map. |
| `fans` | Each named fan's RPM. |
| `gpus` | Highest GPU utilization, each GPU's utilization, memory used/total/free/percentage, power/package power and engine utilization. Model and source identity are attributes. |
| `batteries` | Representative battery percentage/state and each named battery's percentage. The Hub does not supply a separate charge state for every battery. |
| `wifi` | Signal strength in dBm per interface, with interface identity and SSID when available. |
| `smart` | Per-disk status, capacity, power-on seconds/readable duration, cycles, temperature, update timestamp and numeric/readable update age. Device/model/type/firmware/serial are status attributes. |
| `smart_attributes` | Every reported SMART raw attribute, with source name/ID, normalized value, worst value, threshold, raw string and failure flag. Exact raw integers also appear in the `raw_value` string attribute. |
| `containers` | Per-container status, health, CPU, memory, receive/transmit rates, combined bandwidth, image-update availability and last update. Name, ID, image and ports are attributes. |
| `services` | Total/failed service counts and each systemd service's state/substate, current/peak CPU, current/peak memory and last update. |
| `storage_pools` | ZFS/Btrfs pool health/advisory, capacity/allocated/free bytes, usage, read/write rates, scrub state/progress/errors and detail-update time. Per-vdev state/read/write/checksum errors and per-dataset used/available bytes retain source names and mount metadata. |
| `network_monitors` | Probe response average/minimum/maximum, packet loss, hourly summaries, current-window probe/success counts, response sum and sample timestamp. HTTPS certificate expiry/days remaining/issuer and target/protocol/port/DNS/interval/enabled/TLS metadata when available. |
| `package_updates` | Total/security update counts, update availability, last-check timestamp/age and the complete package inventory as attributes, including installed/available versions and security classification. |
| `alerts` | Only the Bridge account's triggered alerts, active count, latest event and that event's resolution. Threshold, duration, pending state and event values are attributes. |
| `system_info` | Uptime/source timestamp, Agent version/connection and system-information attributes: hostname, OS, kernel, architecture, CPU model, cores/threads/sockets, installed memory, container runtime and advertised capabilities. |
| `uptime_human` | Additional readable uptime alongside the original seconds entity. |

The Bridge device also exposes monitored/degraded system counts and an incomplete-inventory indicator. Sample age is an optional diagnostic entity on each server. These diagnostics are always selected.

Existing entities, readable uptime, readable byte companions, extra filesystem usage, combined storage overview and SMART overview entities are enabled by default. Other new entities are discovered disabled unless `enable_all_entities` is enabled.

To enable all selected readings at once, turn on **Settings > Advanced > Entity options and history > Enable optional entities** in the Bridge interface and select **Save changes**.

The Bridge enables new entities through MQTT discovery and existing integration-disabled entities through Home Assistant's API using its Supervisor token. No separate Home Assistant token is needed. Only this Bridge's selected entities are changed. Metric and system filters still apply, and entities disabled explicitly by a user or a disabled device remain disabled. Existing IDs, names and history are preserved. Home Assistant may take a short time to load the enabled entities. Turning the option off restores defaults for new discoveries and leaves existing entity settings intact.

For individual readings, open the server under **Settings > Devices & services > MQTT** and enable the entity in its settings. See the [illustrated entity and dashboard setup](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/docs/dashboards/beszel/SETUP.md) for the steps.

Expanded readings have a `source_timestamp` attribute identifying the published data snapshot. Sizes use bytes, rates use `B/s`, latencies use milliseconds and temperatures use °C. Native bytes take precedence over legacy GiB/MiB fields. Home Assistant handles cumulative counter resets. Vendor SMART attributes retain their source encoding without guessed units or statistics classes.

### MQTT traffic and history writes

`publish_only_changes: true` is enabled by default, including when the option is absent from an existing configuration. Values, meaningful attributes and availability changes are published immediately after the poll observes them. Identical readings and changes only to source timestamps are skipped between refreshes. Original entity IDs, numeric values, units and statistics classes are preserved.

Valid unchanged readings and their identical attribute snapshots are refreshed every `min(60 seconds, expire_after / 2)`, rounded up to the next poll. This keeps expiring readings available and supplies states and metadata to newly enabled entities. An unchanged refresh does not force a Home Assistant state change. Current source timestamps still determine availability on every poll. Missing, stale or invalid readings are never refreshed from the cache.

Attributes such as `source_timestamp`, and grouped `last_updated` and `attribute_timestamps`, describe the last published data change. They are refreshed when the value or another meaningful attribute changes, rather than on every identical observation. Dedicated timestamp and age entities continue to track their actual values. Use the server's **Last sample** entity for the latest system sample time, and availability to determine whether each reading is current. Set `publish_only_changes: false` if templates need timestamp-only attribute updates on every poll.

The cache is kept only in memory and reset on MQTT reconnect or Home Assistant's birth message. Recovery and discovery changes republish current validated values and attributes. Live states and attributes are not retained in MQTT or replayed from disk. History retention remains a separate setting. Actual data changes, counters, diagnostic timestamps and age readings still create normal history entries.

### Readable sizes and rates

Every byte size, cumulative byte counter and byte-per-second rate also has a companion entity with a `readable` name suffix and an `_readable` metric-key suffix. For example, `memory_total_readable`, `disk_capacity_readable` and `network_receive_readable` accompany the original numeric entities. This covers memory, swap, filesystems, disk I/O, network traffic, GPU memory, SMART capacity, containers, services and storage pools, including peak readings.

Readable values automatically select B, KB, MB, GB, TB, PB and larger units, with `/s` for rates and at most two decimal places. Prefixes use powers of 1,000, so 1,000 B becomes `1 KB`, 1,073,741,824 B becomes `1.07 GB` and 125,000,000 B/s becomes `125 MB/s`. Zero is `0 B` or `0 B/s`. Companions are enabled by default and follow the original reading's metric selection, source timestamp and availability.

The original numeric byte entities keep their IDs, values, units and statistics classes. Use readable text entities in dashboard entity cards, and numeric entities for graphs, calculations and automations. Grouped SMART, container and service summaries include the corresponding readable values as attributes alongside raw byte attributes.

All percentage entities publish values rounded to at most two decimal places, including original CPU/memory/disk usage, calculated percentages, per-component values and grouped percentage attributes. For example, `33.333333` becomes `33.33`, and `20.5` keeps one decimal place.

### Optional grouped entities

The default layout keeps individual readings. To reduce the number of entities, enable individual families under **Settings > Advanced > Entity options and history**, then select **Save changes**. Per-system grouping overrides are available under **Bridge > Edit**. Existing installations retain their previous `group_entities` setting as the fallback until a family override is selected.

Grouping keeps one existing status entity per SMART disk and container, and one existing state entity per systemd service. The status/state entity keeps its ID and name. Its other readings become attributes, and replaced detail discovery is removed after a complete, fresh summary has been published. Other metric families and host-wide container/service counts keep their current entities. Here, services means the Hub's systemd inventory; arbitrary OS processes are not collected.

| Summary | State | Attributes when reported |
| --- | --- | --- |
| SMART disk status | Disk health such as `PASSED` or `UNKNOWN`. | Device, model, type, firmware, serial, `capacity_bytes`, `capacity_readable`, `temperature_celsius`, `power_cycles`, `power_on_hours`, `power_on_seconds`, `power_on_human`, `power_on_source_precision_seconds`, `last_updated` and `smart_attributes`. |
| Container status | The Hub's reported status. | Name, container ID, image, ports, `health`, `cpu_usage_percent`, `memory_bytes`, `memory_readable`, `bandwidth_bytes_per_second`, `bandwidth_readable`, `receive_bytes_per_second`, `receive_readable`, `transmit_bytes_per_second`, `transmit_readable`, `update_available` and `last_updated`. |
| Service state | State such as `active` or `failed`. | Service name, `substate`, `cpu_usage_percent`, `cpu_peak_percent`, `memory_bytes`, `memory_readable`, `memory_peak_bytes`, `memory_peak_readable` and `last_updated`. |

`smart_attributes` is a list of the drive's reported properties. Each item includes its name, ID when available, normalized/worst values, threshold, raw value/string and failure flag when reported. Unrecognized vendor fields are preserved. Large raw integers use an exact `raw_value` string. Selecting only `smart_attributes` also selects the disk status needed to carry them. Selecting only `smart` omits the vendor list. Unsupported values stay absent, and stale or ambiguous container receive/transmit samples are omitted. `attribute_timestamps` identifies values with a source timestamp different from the summary's source. With `publish_only_changes`, `last_updated` describes the published snapshot rather than repeated identical observations. Changing readable ages are not included in grouped attributes.

Grouping and enabling are separate settings. The existing defaults still apply: SMART status is enabled by default, while container/service summaries are optional. Use `enable_all_entities` to enable selected integration-disabled summaries in bulk. Turning a family's grouping off restores individual discovery after the next successful fetch. Update dashboards and automations referencing replaced detail entities to use the summary's attributes. Existing detail history is not moved into the summary or deleted by grouping; Home Assistant's configured retention continues to apply.

Attributes can be shown in standard dashboard entity cards and used in templates or automations. They do not get independent numeric history charts or long-term statistics. For a reading that needs its own graph, keep individual mode or create a [template sensor](https://www.home-assistant.io/integrations/template/). For example, replace the ID below with your container status entity:

```yaml
template:
  - sensor:
      - name: "Container CPU"
        unit_of_measurement: "%"
        state_class: measurement
        state: "{{ state_attr('sensor.beszel_server_container_status', 'cpu_usage_percent') }}"
        availability: >-
          {{ has_value('sensor.beszel_server_container_status')
             and state_attr('sensor.beszel_server_container_status', 'cpu_usage_percent') is number }}
```

Fewer entities do not guarantee a smaller Recorder database. Attribute changes also produce state writes, so large or frequently changing attribute lists still have a history cost. See Home Assistant's [MQTT sensor attribute guidance](https://www.home-assistant.io/integrations/sensor.mqtt/#json-attributes-template-configuration).

### Multiple disks and SMART

The original `disk_usage` remains primary filesystem usage. Each extra filesystem gets its own entity. Combined usage is `100 × sum(used) / sum(capacity)` from one source sample. Missing or invalid capacity/usage makes the aggregate unavailable.

Combined capacity describes monitored filesystems. The Hub lacks a complete physical-disk map, so overlapping mounts or shared datasets can count storage twice. SMART capacities and storage pools stay out of the sum. Exclude overlaps using source keys from the filesystem entity's attributes. Use `root` for the primary filesystem:

In **Settings > Advanced > Combined disk totals**, add an exclusion with the system ID and filesystem source key, such as `data-backup`, then select **Save changes**.

SMART entities describe physical devices independently from filesystem usage. A status entity can show `PASSED`, with `/dev/sda`, `CT1000BX500SSD1` and `sat` in its attributes. Numeric entities provide capacity, temperature, cycles and power-on seconds. Readable entities show values such as `20 hours` and `10 hours ago`.

Select the status sensor, then **⋮ > Details**, to view its disk metadata. The [storage dashboard template](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/docs/dashboards/beszel/storage-health.yaml) groups filesystem usage, SMART health and raw/readable uptime. The example below is captured from Home Assistant using controlled test readings.

![Storage, SMART health and uptime dashboard](https://raw.githubusercontent.com/vineetchoudhary/home-assistant-beszel-agent/main/docs/screenshots/beszel-bridge/storage-desktop.webp)

SMART seconds are converted from the Hub's hours value. `source_precision_seconds: 3600` records that limit. Unsupported power metrics are not created from default zeros. Reported attributes provide evidence for legitimate zero hours/cycles. Missing health data never becomes passed.

Readable durations use whole seconds, minutes, hours, days below 60 days, approximate 30-day months below a year, then 365-day years. Examples: `10 mins`, `20 hours`, `1 day`, `30 days`, `6 months`, `1 year` and `10 years`.

### Freshness and availability

Missing or stale readings are unavailable. Source time determines freshness, so frequent polls do not make old data fresh. Current telemetry uses `1m` samples. Peak entities use the latest native `10m` rollup with at least 30 minutes allowed for that interval. Probe freshness allows three configured intervals, with `stale_after` as the minimum. Failed probes do not report zero latency.

SMART, pool details and package inventory use `detail_stale_after`. SMART/pool records are checked every `max(60, poll_interval)` seconds, package inventory every five minutes. The Bridge reads stored SMART data without requesting scans. Timestamps and ages remain readable to explain old data. Pool details use `details_updated`, separately from current metrics. Security-update counts are unavailable when classification is unknown.

Expanded entities stay under their server device. Hub record IDs identify record-backed components. Source-map keys identify filesystems, interfaces and sensors. Display-name changes preserve identity when the source identity stays the same. A changed source-map key creates a replacement component.

HA history starts when entities report. Older history stays in Beszel. Live container inspection, extended service runtime inspection, logs, administrative diagnostics and control actions are outside this monitoring interface.

### History retention

Set **Settings > Advanced > Entity options and history > History retention** to your desired period in the Bridge interface, then select **Save changes**. Enter a whole number from `1` to `365` days. The default, `0`, turns Bridge-managed cleanup off and uses Home Assistant's normal retention.

Positive values request `recorder.purge_entities` for the exact current entity IDs owned and selected by this Bridge, including renamed entities. Other integrations, the global Recorder configuration and the Beszel Hub database are unchanged.

Cleanup is requested after the first successful sync, when the day limit changes, and then once every 24 hours while the Bridge runs. The last request is persisted so restarting does not repeat it. Home Assistant performs cleanup asynchronously, so this is a daily policy rather than an exact rolling cutoff.

Enabling this option or lowering the limit permanently removes older recorded states and their attributes. Increasing the limit or turning cleanup off cannot restore deleted history. Short-term and long-term statistics keep Home Assistant's own retention rules. This option cannot keep history longer than Home Assistant's global `purge_keep_days`, or record entities excluded from Recorder. See [Recorder](https://www.home-assistant.io/integrations/recorder/) and [history data sources](https://www.home-assistant.io/integrations/history/#about-the-data-sources).

Renaming a server or changing the same Hub's URL preserves devices and HA customizations. Excluded systems are removed at the next successful sync. Inaccessible systems and absent components are removed after five minutes of complete successful inventory checks. Incomplete or malformed inventories preserve discovery. An unavailable optional collection affects its readings while other valid data continues.

## Explain unavailable readings

Open **Readings**, choose a system and filter by **Need attention**, **Filtered out**, **Grouped** or **Available**. Click a row for its reason, source timestamp, freshness limit and reading identifier. The interface distinguishes stale/invalid timestamps, missing or invalid values, offline systems, profile/component/system exclusions, grouped properties, Hub/MQTT outages and publication failures. Optional collection notices distinguish permission failures from unsupported Hub collections.

This view describes the source and Bridge publication state. It does not inspect Home Assistant's current entity enable state. **Optional in HA** describes the default, and a valid source can still belong to an entity you disabled in Home Assistant. Grouped properties are attributes of the listed parent entity. After an app restart, readings appear after the next sync, because live values are not stored on disk.

**Download diagnostics** exports connection flags, configuration status and reason counts. The download omits system names, IDs, addresses, credentials, source values, raw errors and exact timestamps. Nothing is uploaded automatically.

## Troubleshooting

| Problem | Check |
| --- | --- |
| Hub connection or TLS error | Direct URL, base path, network access and CA file. |
| Login fails or no systems appear | Use a normal account with a password and shared systems. Check filters. |
| MQTT service unavailable | Start the broker app or choose manual settings. |
| Missing Home Assistant entities | Use the same broker and discovery prefix as Home Assistant, then check for a successful sync. |
| Existing entities stay disabled with `enable_all_entities: true` | Check the Bridge log for a Home Assistant API warning and update/restart the app so Supervisor grants its Core API permission. Entities explicitly disabled by a user or device remain disabled. |
| History retention is not applied | Check the Bridge log for a retention warning, ensure Recorder is enabled, and update/restart the app to grant its Core API permission. Cleanup runs daily and cannot extend Home Assistant's global history limit. |
| Unavailable readings | Open the Bridge's Readings page and expand the reading for its reason and source timestamp. |
| Cannot open the interface directly | Use Open Web UI in Home Assistant. Direct requests outside Supervisor Ingress are rejected. |
| Settings conflict | Another session saved newer settings. Reload the interface before editing again. |
| Readings missing after a Hub update | Check the app log for changed or invalid fields. Other valid readings continue, and affected readings recover automatically when valid data returns. |

The Bridge's Watchdog checks its process and can remain healthy during Hub or broker outages. Check the log and connection diagnostics for those failures.

![Hub outage with unavailable readings](https://raw.githubusercontent.com/vineetchoudhary/home-assistant-beszel-agent/main/docs/screenshots/beszel-bridge/overview-unavailable-desktop.webp)

For container commands, see [advanced diagnostics](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/docs/TESTING.md#bridge-diagnostics). Remove system names, IDs and credentials before sharing diagnostics.

## Clean up or replace a Hub/broker

Open **Settings > Advanced > Remove Bridge discovery** before uninstalling or rotating the Hub's SSH key. The confirmation removes only this Bridge's MQTT discovery and pauses monitoring. Recorded history is retained. Use **Resume monitoring** to rediscover the current selection.

Changing the Hub URL, broker or discovery prefix checks the existing identity. The same verified Hub and broker preserve devices and Home Assistant customizations. If the identity differs or cannot be verified, the interface offers to remove previous discovery before applying the new connection. Cleanup uses the saved previous broker settings. If the old broker is offline, retain the app data and retry after it is available.

For command-line maintenance, `bridge cleanup --data /data` uses the managed settings when present, with a fallback to the legacy options file. Stop the running collector first. Existing legacy one-shot `cleanup: true` imports are still honored, then the saved Bridge remains paused for its next web-interface start. A failed legacy cleanup opens the paused interface so its connection can be corrected and cleanup retried.
