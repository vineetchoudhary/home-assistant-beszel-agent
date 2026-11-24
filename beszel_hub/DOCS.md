# Beszel Hub

Run the Beszel web interface and store Agent readings on **amd64** or **aarch64**.

## Setup

1. [Add this repository](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/docs/INSTALLATION.md#1-add-the-repository) and install **Beszel Hub**.
2. Set `app_url` in **Configuration** to your Hub's address, such as `http://192.168.1.100:8090`.
3. Save and start the app. Open that address and create the first account.
4. Choose **Add System** and use its public key and token to configure an Agent.

Open the Hub through the sidebar or **Open Web UI**. Agents and [Beszel Bridge](https://github.com/vineetchoudhary/home-assistant-beszel-agent/blob/main/beszel_bridge/DOCS.md) use the direct Hub URL. Save and restart after configuration changes.

## Configuration

| Option | Default | Purpose |
| --- | --- | --- |
| `app_url` | Empty | Reachable Hub URL for notification links and generated Agent commands. Include any base path. |
| `ingress_user` | Unset | Email of an existing Beszel user for automatic login through Home Assistant. |
| `environment_vars` | `[]` | Additional Hub settings as `name` and `value` pairs. |

### Hub URL and base paths

If your public Hub URL is `https://example.com/beszel`, include `/beszel` in Agent and Bridge URLs. Direct access on the Home Assistant host uses `http://<home-assistant-ip>:8090/beszel/`.

In `environment_vars`, `APP_URL` or `BESZEL_HUB_APP_URL` overrides `app_url`.

### Automatic login through Home Assistant

Create a Beszel user and set `ingress_user: "you@example.com"` in the app's YAML configuration. Anyone who opens the panel gets that account's access. Use a `readonly` account for shared viewing. Direct access still uses normal login. Clear `ingress_user` and restart to restore panel login.

### Environment variables

Use one `environment_vars` list. Values must be nonempty strings. Quote boolean and numeric values. `BESZEL_HUB_`-prefixed names take precedence over their unprefixed equivalents. [Beszel Hub variables](https://beszel.dev/guide/environment-variables)

To create the first user before database initialization, set both of these values. For an existing database, manage users in Beszel.

```yaml
environment_vars:
  - name: USER_EMAIL
    value: "admin@example.com"
  - name: USER_PASSWORD
    value: "replace-with-a-strong-password"
```

Remove the password entry after setup. `SHARE_ALL_SYSTEMS: "true"` makes every system visible to every user.

### Automatic login for all connections

Set `AUTO_LOGIN` in `environment_vars` to sign in every request as an existing account, including direct port and reverse-proxy access. It takes precedence over `ingress_user`. Remove `AUTO_LOGIN` and `BESZEL_HUB_AUTO_LOGIN` to restore authentication.

If you use `TRUSTED_AUTH_HEADER` with another reverse proxy, restrict `TRUSTED_PROXY_IPS` to that proxy. [Beszel authentication variables](https://beszel.dev/guide/environment-variables)

## Ports and backups

| Port | Purpose |
| --- | --- |
| `8090/tcp` | Hub web UI, Agent/Bridge API and Watchdog. Published as host port `8090` by default. |
| Internal `8099` | Home Assistant Ingress. |

If you change the published port in **Configuration > Network**, update external Agent/Bridge URLs and `app_url`. Internal clients still use `8090`. Disable Watchdog if you remove the published port.

Back up the app to preserve its database, keys and uploads. Home Assistant briefly stops the Hub during backup.

## Troubleshooting

| Problem | Check |
| --- | --- |
| Panel or direct URL will not load | App log, `app_url` base path and published port. |
| Panel auto-login fails | Check that `ingress_user` matches an existing account. |
| Watchdog restarts after network changes | Restore the host port or disable Watchdog. |
| Agent cannot connect | Direct Hub URL, base path, public key, token and both app logs. |

[Report an issue](https://github.com/vineetchoudhary/home-assistant-beszel-agent/issues) with versions and redacted logs.
