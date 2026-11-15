# Changelog

## Unreleased

- Fix optional setting flags being rejected by older running Bridges, and show specific validation errors beside fields, including Advanced options.

- Simplify the Bridge interface to connection status, systems and one setup form, with detailed settings collapsed under Advanced.

- Add an independent Docker image and Compose setup with password sign-in, persistent web settings and optional direct Home Assistant API access.

- Add a Home Assistant Ingress web interface styled to match Beszel for setup, connections, profiles, system overrides, component filters and maintenance, with live settings updates.
- Import existing options into private persistent settings, show the confirmation once per browser and remove the app configuration form.
- Explain unavailable, filtered and grouped readings with source timestamps and redacted diagnostic downloads.

- Enable `publish_only_changes` by default to reduce repeated MQTT traffic and timestamp-only history writes, with an option to restore publishing every poll.
- Preserve source freshness, sensor expiry, newly enabled entity metadata and restart recovery with periodic unchanged snapshots and current-data validation.
- Keep existing entity IDs, numeric readings, MQTT payloads and history retention behaviour.

[View GitHub release v0.21.2](https://github.com/vineetchoudhary/home-assistant-beszel-agent/releases/tag/v0.21.2)
