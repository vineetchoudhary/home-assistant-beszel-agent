# Beszel Agent (NVIDIA GPU)

Monitor system metrics, NVIDIA GPU usage and S.M.A.R.T. disk health in Beszel.

## Requirements

Supports 64-bit Intel/AMD (**amd64**) and ARM (**aarch64**). Disable **Protection mode** for disk health and Home Assistant app statistics. NVIDIA GPU access also requires the host configuration below.

### NVIDIA host requirements

NVIDIA monitoring with this app requires a Linux host running legacy Home Assistant Supervised, NVIDIA drivers and the NVIDIA Container Toolkit. Set NVIDIA as Docker's default runtime. Home Assistant OS cannot provide this runtime. [Home Assistant ended support for Supervised in 2025.12.](https://www.home-assistant.io/blog/2025/12/03/release-202512/#backward-incompatible-changes)

Merge this into the host's `/etc/docker/daemon.json`, preserving its existing settings, then restart Docker:

```json
{
  "default-runtime": "nvidia",
  "runtimes": {
    "nvidia": {
      "path": "nvidia-container-runtime",
      "runtimeArgs": []
    }
  }
}
```

This changes the runtime for every container and is outside Home Assistant's supported setup. Alternatively, run upstream's `henrygd/beszel-agent-nvidia` container on the GPU host. Without GPU access, this app can still report its other metrics. Disabling Protection mode alone does not enable NVIDIA access.

## Setup

1. [Add this repository](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/docs/INSTALLATION.md#1-add-the-repository) and install **Beszel Agent (NVIDIA GPU)**. Use an existing Beszel Hub or install [Beszel Hub](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_hub/DOCS.md) first.
2. In the Hub, choose **Add System**. Copy its public key and token into the app's **Configuration**, then set `hub_url` to the Hub's address. If asked for the monitored host, use Home Assistant's IP address and port `45876`.
3. Set Protection mode as described above, save and start the app. Confirm live readings in the Hub. Save and restart after configuration changes.

## Configuration

Replace the public key and token with the complete values from **Add System**. Replace `192.168.1.100` with your Hub's IP address.

```yaml
key: "ssh-ed25519 REPLACE_WITH_YOUR_HUB_PUBLIC_KEY"
key_file: ""
hub_url: "http://192.168.1.100:8090"
token: "replace-with-system-token"
environment_vars: []
custom_volumes: []
```

| Option | Default | Purpose |
| --- | --- | --- |
| `key` | `""` | Hub's complete SSH public key. For multiple Hubs, use one key per line. Required unless a key file is configured. |
| `key_file` | `""` | File of public keys inside the app, such as `/ssl/beszel_authorized_keys`. Takes precedence over `key`. |
| `hub_url` | `""` | Direct HTTP or HTTPS Hub URL, including its port and any base path. Home Assistant Ingress URLs do not work here. Set it together with `token`, or leave both empty for SSH-only use with one or more Hubs. |
| `token` | `""` | Secret registration token from **Add System**. Set it together with `hub_url`, or leave both empty. |
| `environment_vars` | `[]` | Optional Beszel settings, supplied as `name` and `value` pairs. |
| `custom_volumes` | `[]` | Optional checks for paths already visible inside the app. Leave empty for normal use. |

## Advanced options

Use the common Agent instructions for [multiple Hubs and key files](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_agent/DOCS.md#multiple-hubs-and-key-files), [token files](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_agent/DOCS.md#registration-token-from-a-file), [environment variables](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_agent/DOCS.md#environment-variables), [private HTTPS certificates](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_agent/DOCS.md#private-https-certificates) and [custom volume checks](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_agent/DOCS.md#custom-volume-checks).

## NVIDIA GPU configuration

GPU detection is automatic. To override it, add these variables to `environment_vars`:

| Variable | Value |
| --- | --- |
| `GPU_COLLECTOR` | `nvidia-smi`, `nvml` or `nvtop`. `nvml` is amd64-only. Use `nvidia-smi` on aarch64. |
| `SKIP_GPU` | `"true"` to disable GPU monitoring. |

```yaml
environment_vars:
  - name: GPU_COLLECTOR
    value: "nvidia-smi"
```

See the [GPU guide](https://beszel.dev/guide/gpu) for collector details.

## S.M.A.R.T. configuration

Drives are detected automatically. Use [SMART_DEVICES](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_agent_smart/DOCS.md#smart-configuration) to choose disks or device types.

## Ports and backups

| Port | Purpose |
| --- | --- |
| `45876/tcp` | Agent connection from the Hub. |
| `45877/tcp` | Home Assistant Watchdog, when enabled. |

Run only one Agent variant at a time because they share ports. Include the app in Home Assistant backups. Keep credentials private when sharing configuration or logs.

## Troubleshooting

| Problem | Check |
| --- | --- |
| App will not start | Configure `key` or `key_file`. Set `hub_url` and `token` together or leave both empty, then check the app's Log tab. |
| No readings in the Hub | Check the Hub URL, public key, token and network connection. |
| HTTPS or `CA_CERT_FILE` error | Check the Hub hostname, PEM CA file and its `/ssl` path. |
| Missing app statistics | Disable Protection mode. |
| Missing temperatures | Check whether the host exposes sensors under `/sys/class/hwmon` or `/sys/class/thermal`. |
| Missing GPU readings | Check the NVIDIA runtime requirements and whether the startup log can query a GPU. |
| Missing disk health | Disable Protection mode and check detected drives and any `SMART_DEVICES` override. |
| Repeated Watchdog restarts | Check startup errors and port `45877`. If another service uses that port, disable **Watchdog** on the **Info** tab and restart. |

[Report unresolved problems](https://github.com/vineetchoudhary/home-assistant-beszel-agent/issues) with app/HA versions and logs with credentials removed.
