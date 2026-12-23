# HA OS acceptance checklist

For contributors testing on a disposable or backed-up Home Assistant system. Record the app, HA OS, Supervisor, Core, Hub and architecture versions with each result. These manual checks track platform acceptance separately from the automated publishing checks.

The [real Supervisor test](TESTING.md#real-supervisor) automates installation, the options import on upgrade, direct-access rejection and startup in a container. The items below still need an actual Home Assistant OS system.

- [ ] Install and configure the Bridge using the [setup guide](../beszel_bridge/DOCS.md#setup), with Protection mode enabled.
- [ ] Open the unconfigured app through Ingress, complete web setup, and confirm there is no generated Configuration form. Upgrade an existing installation and confirm all options import, IDs survive and later Supervisor options rewrites do not replace web edits.
- [ ] Verify authenticated Ingress access, admin sidebar visibility, direct-access rejection, relative asset paths, private backups and password redaction on actual Supervisor.
- [ ] Apply global profiles, per-system overrides, per-family grouping and component filters without an app restart. Check excluded discovery, restoration, reading reasons and conflicting browser edits.
- [ ] Connect a local Hub by its internal hostname on `8090`, with its published port enabled and disabled. Verify base paths and access independent of Ingress.
- [ ] Connect a remote Hub over LAN and HTTPS, including a base path and a private CA in read-only `/ssl`. Reject untrusted certificates.
- [ ] Verify recorded Hub versions, readonly sharing, no shared systems, reduced permissions, session expiry and password changes. Check that newer version metadata is accepted and malformed fields leave other readings and servers working.
- [ ] Test Supervisor and manual MQTT settings, TLS, custom discovery prefixes, rejected credentials, delayed startup and HA rediscovery.
- [ ] Restart HA, Hub, broker and Bridge in different orders. Check recovery with fresh data, no duplicate devices and no Watchdog restart loop during upstream outages.
- [ ] Verify device grouping, metric units, source timestamps, valid zero values, missing sensors, system status and system/metric filters. Test pagination and partial or malformed responses.
- [ ] Under **Settings > Advanced > Entity options and history**, check each grouping option defaults off. Toggle families independently and per system. Verify summary IDs, attributes, detail discovery removal/restoration, SMART precision and stale rates.
- [ ] Check **Enable optional entities** defaults off. Enable it and verify Supervisor grants Core API access, existing entities are enabled in bulk, filters apply, and explicit user/device disables and customizations survive.
- [ ] Check **History retention** defaults to `0`. On disposable Recorder data, verify cleanup preserves recent/unrelated history and its daily schedule across restarts. Disabling it must stop cleanup requests.
- [ ] Verify numeric byte entities retain their identities, readable companions change units automatically and percentages use at most two decimal places. Check change-only publishing keeps fresh readings available without repeated static history writes.
- [ ] Rename servers and HA entities, change the same Hub's URL and restore a backup. Existing identity and customization must survive.
- [ ] Test Hub replacement, exclusions, inaccessible-system removal and cleanup with an offline old broker. Preserve unrelated MQTT topics.
- [ ] Import all three dashboard templates on desktop and mobile using actual entity IDs. Check readable units, missing metrics, unavailable readings and history. Capture current Bridge/Settings, system options and reading explanations in both themes and at narrow widths.
- [ ] Test native amd64 and aarch64 installations. Record emulation separately. Verify GPU and S.M.A.R.T. behavior on physical hardware before making hardware claims.
- [ ] Confirm existing Hub and Agent apps still install, start, connect and restore from backups.
- [ ] Resolve failures and include results in the release change. See [Bridge release checks](RELEASE.md#bridge-release-checks) for the automated publishing checks.
