# Bridge settings reference

See [Home Assistant setup](DOCS.md) or [Docker setup](DOCKER.md). **Test connections** checks the current form without saving or changing entities. **Connect** or **Save changes** applies it immediately. **Discard** restores the saved settings.

## Connections

| Field | Default | What to enter |
| --- | --- | --- |
| Hub URL | Required | Direct HTTP/HTTPS URL with any port and base path, such as `https://example.com/beszel`. Leave out credentials, queries, fragments and Ingress paths. |
| Email | Required | Regular Hub account with shared systems, preferably `readonly`. Use password login. Superusers, Agent tokens, OAuth-only accounts and interactive MFA are unsupported. |
| Hub password | Required on setup | Blank keeps the saved password. Update it here when it changes in the Hub. |
| Broker | Use Home Assistant broker | Uses Supervisor's MQTT service. Choose **Enter broker details** for another broker. Docker uses manual details. |
| Host | Required for manual MQTT | Hostname or IP, such as `mosquitto`, with the port entered separately. |
| Port | `1883` | Broker port from `1` to `65535`. Enter `8883` if your TLS broker uses it. |
| Username | Empty | Broker username. Leave empty for anonymous MQTT. |
| MQTT password | Empty | Blank keeps the saved password. Select **Clear saved MQTT password** under **Advanced > Certificates and saved credentials** to remove it. |
| Use TLS | Off | Enable when the broker uses TLS. The Bridge verifies the certificate and hostname. |

Use addresses the Bridge can reach. For the Hub app, use Home Assistant's IP and published Hub port, or the Hub's internal app hostname on `8090`. If you remove the published port, disable the Hub Watchdog that uses it. Docker containers on a shared network can use service names and container ports.

### Certificates and saved credentials

**Hub CA certificate** and **MQTT CA certificate** in this section accept PEM files under `/ssl`, such as `/ssl/beszel-ca.pem`. Blank uses system trust. The HA app mounts `/ssl` read-only. Add the mount yourself in Docker.

### Home Assistant API (optional)

The app uses its Supervisor permission. Docker needs a direct API connection to enable existing integration-disabled entities or apply Bridge history retention. MQTT readings work without this connection. The section also appears in the HA app if a direct connection was imported.

| Field | Default | What to enter |
| --- | --- | --- |
| Home Assistant URL | Empty | Direct HTTP/HTTPS URL, such as `http://homeassistant:8123`. Set it together with a token. |
| Access token | Empty | Administrator's long-lived access token from their Home Assistant profile. Blank keeps the saved token. |
| CA certificate | Empty | PEM file under `/ssl` for a private HTTPS certificate. |
| Clear saved access token | Off | Select to remove the token. Also clear the URL and CA certificate to disconnect the direct API. |

## Monitoring profiles

Choose the default under **Settings > Readings > Monitoring profile**. Profile selection controls publication. **Enable optional entities** controls which optional readings HA enables.

| Profile | Selection |
| --- | --- |
| Essentials (default) | CPU usage, memory, filesystems, traffic rates, uptime and sample time. |
| Storage | Essentials plus disk I/O, swap, SMART overview and storage pools. |
| Network | Essentials plus network interfaces and totals, Wi-Fi and network monitors. |
| Full monitoring | All supported families, including optional details. |
| Custom | Selected families and original readings. An empty selection publishes only status and diagnostics. |

### Custom readings

A family includes its original readings and readable companions. For a narrower selection, open **Individual original readings** to choose individual CPU usage, memory usage, disk usage, temperature, receive/transmit rate, uptime or last-sample entities.

| Family | Readings when reported by the Hub |
| --- | --- |
| CPU | Total/per-core usage, breakdown, 1/5/15-minute load and native 10-minute peak. |
| Memory | Usage, total/used/free, cache, ZFS ARC and peak used memory. Free is total minus used. |
| Swap | Usage and total/used/free when capacity is positive. |
| Filesystems | Primary, extra and combined capacity/used/free/usage. |
| Disk I/O | Rates, counters, utilization, latency and native peaks. |
| Network interfaces | Aggregate/per-interface rates, totals, bandwidth and peaks. |
| Temperatures | Highest observed temperature and named sensors. |
| Fans | Named fan speeds in RPM. |
| GPUs | Utilization, memory, power and engine usage. |
| Batteries | Representative state/percentage and named battery percentages. |
| Wi-Fi | Signal in dBm and SSID. |
| SMART disks | Health, capacity, power-on time, cycles, temperature and update time/age. |
| SMART attributes | Vendor raw/normalized/worst/threshold values and failure flags. Large raw integers also have an exact `raw_value` string. |
| Containers | Status, health, CPU, memory, traffic and image update details. |
| System services | Systemd counts, state/substate, CPU/memory and peaks. |
| Storage pools | ZFS/Btrfs capacity, health, I/O, scrub progress/errors, vdev errors and datasets. |
| Network monitors | Probe response, loss, hourly summaries, counts and TLS certificate details. |
| Package updates | Total/security counts, availability, last check and package inventory. |
| Alerts | The Bridge account's triggered alerts, count and latest event/resolution. |
| System information | Uptime, sample time, Agent connection/version, and host, OS and runtime metadata. |
| Readable uptime | Text duration alongside uptime in seconds. |

Home Assistant enables core readings, readable system and disk sizes, filesystem overview and SMART overview by default. Most expanded detail entities start disabled, together with their readable companions. Unsupported readings are omitted or marked unavailable.

A container keeps its entities when it is recreated under the same name, for example by an image update. Containers that share a name are told apart by their Docker ID.

## Per-system settings

On **Bridge**, select **Edit** beside a system.

| Option | Behavior |
| --- | --- |
| Monitor this system | **Use default** follows the global ID lists. **Yes** and **No** override them. |
| Monitoring profile | Inherit the default or choose a profile. **Custom** opens the system's reading selection. |
| Choose components | Uncheck components to exclude their exact source IDs. Name filters still apply. |
| Advanced > Detail grouping | Inherit, group as attributes or keep separate entities for each supported family. |
| Advanced > Name filters | Replace the default name filter for a family. **Use default filter** restores inheritance. Both lists empty allows every name in the family. |
| Use all defaults | Reset this system's overrides. Select **Save changes** to apply. |
| Check readings | Open reading status for this system. |

![Per-system profile and component selection](../docs/screenshots/beszel-bridge/web-system-settings.webp)

### Component filters

Under **Settings > Advanced > Component filters**, select a family and choose **Add filter**. Enter one case-sensitive name or ID pattern per line. `*` matches across `/` and `?` matches one character. Empty includes allow every name. Exclusions win.

| Example exclusion | Result |
| --- | --- |
| Network interfaces, `veth*` | Omit temporary virtual interfaces. |
| Containers, `backup-*` | Omit matching containers. |
| SMART disks, `/dev/sdb` | Omit the disk when its source name matches. |

Filters remove discovery at the next successful sync. Restoring an included component reuses its identity. Use **Combined disk totals** to change which filesystems contribute to totals.

## Entity options and history

These settings are under **Settings > Advanced > Entity options and history**.

| Field | Default | Behavior |
| --- | --- | --- |
| Enable optional entities | Off | Enable new selected entities and existing integration-disabled entities. Preserve explicit user/device choices. Turning it off keeps prior enable choices. |
| Group SMART disks details | Off | Put selected measurements and vendor attributes on one health entity per disk. |
| Group Containers details | Off | Put CPU, memory, traffic and other details on one status entity per container. |
| Group System services details | Off | Put substate, CPU and memory details on one state entity per service. |
| History retention (days) | `0` | Use normal HA retention. Values `1`–`365` permanently delete older recorded states for selected, owned entities. |

Legacy grouping choices are preserved. Grouping keeps the summary entity's identity and replaces separate details after a complete, fresh sync. Turn grouping off to restore separate discovery. Use separate entities for individual charts and statistics. Grouping preserves existing history.

### History retention

Cleanup runs after a successful sync, when the day limit changes, and at most every 24 hours otherwise. It uses exact registered entity IDs, including renamed IDs. Home Assistant handles cleanup asynchronously and retains its global retention and statistics policies. Increasing the limit cannot restore deleted states.

Enabling existing optional entities and applying retention require Supervisor permission or the [direct API connection](#home-assistant-api-optional). MQTT readings continue if that API is unavailable.

## Publishing and freshness

| Field | Default | Behavior |
| --- | --- | --- |
| Publish only changed readings | On | Skip identical values and timestamp-only attribute changes. Refresh fresh unchanged readings periodically to keep HA entities available. |
| Update interval (seconds) | `30` | Poll the Hub every `15`–`300` seconds. |
| Reading expiry (seconds) | `0` | Automatic uses the greater of 180 seconds and three poll intervals. An explicit value must be between that minimum and `86400`. |
| Detail expiry (seconds) | `172800` | SMART, storage pool details and package inventory expire after `3600`–`31536000` seconds. |

Fresh unchanged values refresh after the earlier of 60 seconds or half their MQTT expiry, checked on each poll. Reconnects and HA's MQTT birth message send fresh readings again. Keep the clocks of the Hub and the Bridge synchronized. Readings from more than 30 seconds in the future are unavailable, and reading status explains a **Clock difference** in either direction. Use **Last sample** for the latest source time. When change-only publishing is on, attribute timestamps refer to the last published data change.

## System selection by ID

**Include system IDs** and **Exclude system IDs** accept 15-character Hub IDs separated by lines, spaces or commas. Both default to empty. Empty includes allow all accessible systems. Exclusions win unless a system has its own **Yes** or **No** override.

## Combined disk totals

Choose **Add exclusion** and enter a **System ID** and **Filesystem source key**, such as `root` for the primary filesystem. Other keys appear in the filesystem entity attributes. Choose **Remove** to restore a filesystem's contribution.

Exclude duplicate capacity from overlapping mounts or datasets. Combined usage is total used divided by total capacity. Individual filesystem readings remain available. SMART capacities and storage pools are separate.

## MQTT discovery

**Discovery prefix** defaults to `homeassistant` and accepts letters, numbers, underscores and hyphens. **Home Assistant status topic** defaults to `homeassistant/status` and accepts an exact topic without wildcards. Match the MQTT integration's prefix and birth topic.

## Reading status and maintenance

**Bridge > Check reading status** supports search, system selection and availability filters. Expand a row for its reason, source timestamp, expiry, identifier and any grouped parent. **Optional in HA** describes the default enable setting.

![Expanded reading with source time, freshness limit and availability](../docs/screenshots/beszel-bridge/web-reading-status.webp)

| Control | Action |
| --- | --- |
| Theme | Switch light/dark mode and remember the browser preference. |
| Refresh | Request a sync using saved settings. Save or discard changes first. |
| Download diagnostics | Download connection flags and aggregate reading reasons with addresses, IDs, values and credentials excluded. |
| Pause monitoring / Resume monitoring | Pause or restart collection and publication. Pause survives restarts and settings changes. |
| Remove Bridge discovery | Remove owned discovery and pause after confirmation. Resume rediscovers the selected readings. Recorded history stays in HA. |
| Sign out (Docker) | End the session. A session also expires after 12 hours or on restart. |

### Connection changes and cleanup

If the new connection cannot be verified as the same Hub and broker, the Bridge asks to remove its old discovery. Keep the old broker and settings available until cleanup succeeds. If the old broker is gone or has a new address, confirm **Apply without it**. Entities of the same Hub then keep their IDs and history on the new broker. The Bridge follows on its own when Supervisor provides another broker. A failed first-time setup can be corrected directly if no discovery was published. Clean up before replacing the Hub or rotating its SSH key.

Excluded systems are removed on a successful sync. Inaccessible systems and missing components require five minutes of consecutive complete inventories before removal.

## Reading formats and backups

Byte sizes, counters and B/s rates have `_readable` companions using decimal units, for example `1000 B` becomes `1 KB`. Use the original numeric entities for charts and calculations. Percentages and readable values use at most two decimals. Readable durations use seconds through years, including approximate 30-day months.

Back up all of `/data`, including owner-only `bridge-settings.json` and the discovery manifest. Legacy options import once. A nonempty old metric list becomes **Custom** and an empty list becomes **Full monitoring**. An imported `cleanup: true` attempts cleanup and leaves monitoring paused.
