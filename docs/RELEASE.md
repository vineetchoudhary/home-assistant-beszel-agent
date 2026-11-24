# Publishing releases

Use the [Build and Publish workflow](../.github/workflows/publish.yml) to publish app images and GitHub releases.

| Trigger | Behavior |
| --- | --- |
| Scheduled, every 8 hours | Check upstream, update versions and pins, publish images and create a release. Skip when current. |
| Tag `vX.Y.Z` or `vX.Y.Z.W` | Build all apps using the tag's version and existing Beszel pins. |
| Manual run | Choose `all`, `all-except-bridge`, or one app. Set `bridge_version` with `bridge` to publish an independent Bridge update. |

## Manual build choices

| `image_type` | Directory |
| --- | --- |
| `all` | All apps |
| `all-except-bridge` | All Agent variants and Hub, excluding Bridge |
| `stable` | `beszel_agent` |
| `smart` | `beszel_agent_smart` |
| `intel` | `beszel_agent_intel` |
| `amd` | `beszel_agent_amd` |
| `nvidia` | `beszel_agent_nvidia` |
| `hub` | `beszel_hub` |
| `bridge` | `beszel_bridge` |

These choices and version overrides are available only on **Run workflow**. Select a branch for a manual run so the workflow can commit its version updates. Scheduled checks and pushed `v*` tags always select all apps.

To release an upstream update while leaving Bridge untouched, select `all-except-bridge`. The workflow updates, tests and publishes the six Agent/Hub apps, then creates the normal `v<version>` tag and release. It skips Bridge checks and preserves its files. If upstream is current, `force_rebuild` rebuilds those six images without a new release.

To publish only Bridge, select `bridge` with a newer `bridge_version`, such as `0.21.2.1`. The workflow tests the pinned Hub, updates only Bridge and publishes both images plus a `bridge-v<version>` release. It preserves Agent/Hub versions, does not replace **Latest** and does not trigger a full build. Leave the version blank for a rebuild without a release. Versions require three or four numeric components. Older versions are rejected. A newer explicit version creates a release even with `force_rebuild`.

Other single-app choices rebuild the selected app at the current shared Agent/Hub version and create no GitHub release. `bridge_version` is accepted only with `image_type=bridge`.

When adding an app, update the workflow's app table and choices and the release planner's `IMAGE_TYPES`. Publish its images before advertising installation because unchanged versions can make scheduled runs skip it.

## Versions and architectures

The six Agent/Hub apps share the version in `beszel_agent/config.yaml` and pin upstream binaries in `beszel_version`. Automatic releases update both. Tag releases keep existing binary pins. Bridge can use an independent app version. Each image must match its app's version, and full builds preserve a newer Bridge version.

The Bridge has no bundled Beszel binary. Its [compatibility policy](../beszel_bridge/compatibility.json) records tested Hub versions. New versions are accepted automatically, and the workflow tests the candidate Hub before publishing.

Images use one multi-architecture manifest without an `-{arch}` suffix. Intel is amd64-only. Other images support amd64/arm64. NVIDIA uses the Debian base. The workflow tests a local amd64 image before publishing.

## Bridge release checks

Bridge and full-repository releases run the Bridge checks against the candidate Hub version before publishing, including managed-settings, Ingress and standalone Docker checks. There is no manual readiness flag. The Bridge uses the stable app stage.

Selecting Bridge also publishes `ghcr.io/vineetchoudhary/beszel-bridge` from Dockerfile target `standalone`, alongside the existing Supervisor image. Both use the Bridge's version, `latest`, amd64 and arm64. `all-except-bridge` skips both. The standalone target has no Home Assistant labels or Supervisor entrypoint, and publication remains part of the selected release workflow.

1. The workflow checks unit tests, captured fixtures, builds and real Hub, MQTT and Home Assistant behavior, including invalid-field isolation and recovery.
2. Capture sanitized fixtures for new Hub versions and record successful coverage in `tested_hub_versions` in [compatibility.json](../beszel_bridge/compatibility.json).
3. Use the [HA OS checklist](MANUAL_CHECKLIST.md) to record Supervisor installation and physical platform acceptance separately. This checklist does not disable publishing.
4. Verify published image tags and installation on both architectures before announcing availability.

## Renaming an image

Publish the new image for every supported architecture, then bump the app version so Home Assistant detects the change. Keep the app slug unchanged to preserve options and data. Retain old image packages for existing installations that need repairs or rebuilds.
