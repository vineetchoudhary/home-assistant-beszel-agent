# Security

Only the latest release receives security fixes.

Report app vulnerabilities through a private [GitHub advisory](https://github.com/vineetchoudhary/home-assistant-beszel-agent/security/advisories) or [email](mailto:vineet@developerinsider.co). For upstream issues, contact the [Beszel maintainers](https://github.com/henrygd/beszel/security).

Agent and Hub image builds install a Beszel release asset only if it matches the SHA-256 pinned in the app's `beszel_sha256`. This detects an asset that was replaced, corrupted or altered in transit after its version was pinned. The digest comes from the same GitHub release, so it cannot detect a release that was already malicious at that moment.

The Bridge stores credentials in an owner-only file under `/data`. Protect backups and use HTTPS for network access. Settings reads and diagnostic downloads omit credentials. [Bridge settings](../beszel_bridge/CONFIGURATION.md)

The HA app uses Supervisor's Core API permission. Docker can use an optional administrator token. Optional-entity enabling preserves explicit user/device disables. [History retention](../beszel_bridge/CONFIGURATION.md#history-retention) targets exact owned entity IDs and keeps the global Recorder policy.
