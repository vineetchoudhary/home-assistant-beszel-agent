# Publishing releases

Use the [Build and Publish workflow](../.github/workflows/publish.yml) to publish app images and GitHub releases.

| Trigger | Behavior |
| --- | --- |
| Scheduled, every 8 hours | Check upstream, update versions and pins, publish images and create a release. Skip when current. |
| Tag `vX.Y.Z` or `vX.Y.Z.W` | Build all apps at the tag's version with existing Beszel pins, then create the GitHub release if the tag has none. The tagged commit must already contain that version, or the run fails before building. |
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

To publish only Bridge, select `bridge` and set `bridge_version`, such as `0.21.2.1`. It can match the version already prepared in Git or be newer. The workflow tests the pinned Hub, updates only Bridge and publishes both images plus a `bridge-v<version>` release. Agent/Hub versions and **Latest** stay unchanged. Leave the version blank for a rebuild without a release. Older versions and existing release tags are rejected before publication.

Release runs share a concurrency group across branches and scopes, and queued runs wait their turn in order. They check out the selected branch when starting, prepare versions before compatibility checks, and build each image with its own app version. `force_rebuild` does not suppress a release when upstream changes.

Other single-app choices rebuild the selected app at the current shared Agent/Hub version and create no GitHub release. `bridge_version` is accepted only with `image_type=bridge`.

When adding an app, update the workflow's app table and choices and the release planner's `IMAGE_TYPES`. For one that bundles Beszel, create its checksums with `./scripts/pin-checksums.py VERSION DIRECTORY`. Publish its images before advertising installation because unchanged versions can make scheduled runs skip it.

## Versions and architectures

The six Agent/Hub apps share the version in `beszel_agent/config.yaml` and pin upstream binaries in `beszel_version` and their checksums in `beszel_sha256`. Automatic releases update all three. A Beszel release without checksums stops the run before anything is built. Tag releases keep existing binary pins. Bridge can use an independent app version. Each image must match its app's version, and full builds preserve a newer Bridge version.

For a shared app release, use `./scripts/bump-version.sh 0.21.2.1 --no-changelog`, update each changelog, commit and push to the default branch, then push the `v0.21.2.1` tag on that commit to build all apps with their existing upstream pins. Tag runs push no commits: the run fails unless the tagged commit has the Agent/Hub apps at the tag's version and Bridge at that version or newer, and Home Assistant offers the update only from the default branch. The default `all` scope preserves a newer Bridge version; add `--scope bridge` for Bridge-only preparation. Add `--beszel` only for an upstream update, which also pins the checksums; app versions allow three or four components, upstream pins exactly three. The workflow's `all-except-bridge` option does not publish such a pre-bumped version: with upstream unchanged it skips, or with `force_rebuild` rebuilds the six images without a tag or release.

The Bridge has no bundled Beszel binary. Its [compatibility policy](../beszel_bridge/compatibility.json) records tested Hub versions. New versions are accepted automatically, and the workflow tests the candidate Hub before publishing.

Images use one multi-architecture manifest without an `-{arch}` suffix. Intel is amd64-only. Other images support amd64/arm64. NVIDIA uses the Debian base. The workflow tests a local amd64 image before publishing.

## Bridge release checks

Bridge and full-repository releases run the Bridge checks against the candidate Hub version before publishing, including managed-settings, Ingress and standalone Docker checks. There is no manual readiness flag. The Bridge uses the stable app stage. The [validation workflow](TESTING.md#continuous-integration) runs the same suites on every push, so check that it passed on the release commit before pushing a tag.

Selecting Bridge also publishes `ghcr.io/vineetchoudhary/beszel-bridge` from Dockerfile target `standalone`, alongside the existing Supervisor image. Both use the Bridge's version, `latest`, amd64 and arm64. `all-except-bridge` skips both. The standalone target has no Home Assistant labels or Supervisor entrypoint, and publication remains part of the selected release workflow.

1. The workflow checks unit tests, captured fixtures, builds and real Hub, MQTT and Home Assistant behavior, including invalid-field isolation and recovery.
2. Capture sanitized fixtures for new Hub versions and record successful coverage in `tested_hub_versions` in [compatibility.json](../beszel_bridge/compatibility.json).
3. Use the [HA OS checklist](MANUAL_CHECKLIST.md) to record Supervisor installation and physical platform acceptance separately. This checklist does not disable publishing.
4. Verify published image tags and installation on both architectures before announcing availability.

## Renaming an image

Publish the new image for every supported architecture, then bump the app version so Home Assistant detects the change. Keep the app slug unchanged to preserve options and data. Retain old image packages for existing installations that need repairs or rebuilds.
