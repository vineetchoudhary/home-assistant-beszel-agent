# Testing

Run commands from the repository root. Install Docker, Git and Python 3 with PyYAML for container tests. Bridge checks use Go 1.26+ or a Docker fallback. The Bridge end-to-end lab also needs OpenSSL.

| Check | Command |
| --- | --- |
| App configuration, versions and lint | `./scripts/test-apps.sh --static` |
| App image builds and startup | `./scripts/test-apps.sh` |
| Startup using mock Supervisor options | `./scripts/test-apps.sh --supervisor` |
| Hub registration and readings from all Agent variants | `./scripts/test-e2e.sh --all-agents` |
| Two Hubs reading one SSH-only Agent | `./scripts/test-e2e.sh --multi-hub` |
| Agent SSH key sources and authorization | `python3 scripts/test-agent-keys.py` |
| Container runner regressions | `python3 -B scripts/test-ci-runners.py` |
| Release planning and simulated publication | `python3 -B scripts/test-release-workflow.py` |
| Bridge Go tests, vet, format and Linux builds | `./scripts/test-bridge.sh` |

Release regressions cover different Bridge and Agent/Hub versions across scheduled updates, tag builds, forced rebuilds, every manual scope and the local bump helper. They run the workflow's own steps against a temporary Git remote with stubbed `gh` and Docker, so nothing is published.

Pass an app directory to test one app, or `--no-smoke` to build without starting containers. `test-e2e.sh --keep` prints URLs, login and cleanup details for its lab. Use `test-e2e.sh --clean` to remove retained lab resources.

## Bridge integration

```sh
python3 scripts/test-bridge-e2e.py --build --web-interface --report .artifacts/bridge/report.json
python3 scripts/test-bridge-standalone.py --build
```

The first command runs Hub, Agent, MQTT, Home Assistant and the Bridge through simulated Ingress. It checks publication, discovery, retention, profiles, recovery and the dashboard templates. The second checks the standalone image's login, persistent settings, MQTT readings and direct HA API. Its report is at `.artifacts/bridge/standalone/report.json`.

Use `--hub-version VERSION` to select a Hub without changing repository pins. To repeat the compatibility matrix, use `0.20.0`, `0.21.0`, `0.21.1` and `0.21.2`. See [tested versions](../beszel_bridge/compatibility.json). Container tests exercise the real MQTT and HA integrations using isolated data. Use the [HA OS checklist](MANUAL_CHECKLIST.md) for native platform and hardware checks.

### Bridge web interface

The DOM form tests need Node 24 or newer.

```sh
npm install --prefix /tmp/bridge-ui-tests --no-audit --no-fund jsdom@27.4.0
BESZEL_BRIDGE_UI_TEST_MODULES=/tmp/bridge-ui-tests/node_modules node --test scripts/test-bridge-web.cjs
```

Use the browser on the retained integration lab to check sign-in, connections, settings, per-system editing, reading details and light/dark layouts. Run `cd beszel_bridge && go test -race ./...` for the Go race detector.

### Setup screenshots

```sh
python3 scripts/test-bridge-e2e.py --build --web-interface --keep --prepare-screenshots --report .artifacts/bridge/screenshots/session.json
```

The report lists test URLs and cleanup details. Use `/Applications/Google Chrome for Testing.app` at **1280 × 800** desktop and **390 × 844** mobile. Capture desktop forms full-page and mobile at its viewport. Use the standalone lab for Docker setup. Review images for credentials before saving them under `docs/screenshots/beszel-bridge`. Update the [capture notes](screenshots/beszel-bridge/README.md) with versions and fixture sources.

### HA Apps Preview

Run `python3 scripts/ha-apps-preview.py`, then serve `.artifacts/bridge/screenshots/ha-apps-preview` on loopback. Capture the `main` element at **1800 × 376** as `docs/screenshots/beszel-apps.jpg`.

### Bridge fixtures

`--capture-fixtures .artifacts/bridge/fixtures/VERSION` captures Hub info, system inventory and the latest `1m` sample. Remove credentials and sanitize identifying fields consistently. Preserve response shapes, values and source timestamps. Keep malformed cases and the synthetic hardware fixture separate. [Fixture details](../beszel_bridge/testdata/README.md)

## Diagnostics

Inside a running Bridge container, use `bridge status` for connection readiness, `bridge check` for selected systems and sample freshness, and `bridge health` for process liveness. Remove system identifiers before sharing output. The web interface's **Download diagnostics** provides an aggregate report.

## Continuous integration

The [validation workflow](../.github/workflows/validate.yml) runs static, web form, and Agent SSH checks. The manual **full** run adds image builds, startup checks, both Bridge integration suites, and the Hub version matrix.
