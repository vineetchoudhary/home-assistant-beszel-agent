#!/usr/bin/env python3
"""Install, upgrade and start the apps under a real Home Assistant Supervisor.

The mock Supervisor in test-apps.sh answers the way this repository expects.
This lab asks the real one. Home Assistant's own app devcontainer runs a
Supervisor with a private Docker daemon, so nothing here touches the host's
other containers or images. The apps are loaded as local apps: the Supervisor
validates each config.yaml, builds the images itself, stores the options and
starts the containers exactly as it does on a Home Assistant OS install.
"""

import argparse
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import tempfile
import time


ROOT = Path(__file__).resolve().parent.parent
DEVCONTAINER = "ghcr.io/home-assistant/devcontainer:6-apps"
# The last Bridge release that was configured through Supervisor options. Its
# users upgrade straight to a release that manages its own settings.
LEGACY_BRIDGE_TAG = "v0.21.2"
LEGACY_BRIDGE_OPTIONS = {
    "cleanup": False, "hub_url": "http://hub.invalid:8090", "hub_email": "reader@example.com",
    "hub_password": "supervisor-lab-only-password", "hub_ca_file": "", "mqtt_source": "manual",
    "mqtt_host": "broker.invalid", "mqtt_port": 1883, "mqtt_username": "", "mqtt_password": "",
    "mqtt_tls": False, "mqtt_ca_file": "", "include_systems": [], "exclude_systems": [], "metrics": [],
    "group_entities": False, "enable_all_entities": False, "history_retention_days": 0,
    "poll_interval": 45, "stale_after": 0, "detail_stale_after": 172800, "disk_aggregate_exclude": [],
    "discovery_prefix": "homeassistant", "ha_status_topic": "homeassistant/status",
}
TEST_KEY = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEVS7RCrzT7kxYP9+bcALqVpvX3apD8u7OOfwlGfYkXR test@test-supervisor"
# Run inside the Supervisor's CLI container, which holds an API token. A body
# travels on standard input, never in a command line.
API_CALL = ('if [ "$2" = body ]; then set -- "$1" --data-binary @-; else set -- "$1"; fi; '
            'curl -sS -m 1500 -X "$@" -H "Authorization: Bearer $SUPERVISOR_TOKEN" '
            '-H "Content-Type: application/json" "http://supervisor$API_PATH"')


def config_value(directory, key):
    match = re.search(rf'^{key}: "([^"]+)"$', (ROOT / directory / "config.yaml").read_text(), re.M)
    if not match:
        raise RuntimeError(f"{directory}/config.yaml has no quoted {key}")
    return match.group(1)


def config_arches(directory):
    block = re.search(r"^arch:\n((?:  - .+\n)+)", (ROOT / directory / "config.yaml").read_text(), re.M)
    return re.findall(r"  - (\S+)", block.group(1))


class Lab:
    def __init__(self, args):
        self.args = args
        self.name = f"beszel-supervisor-test-{os.getpid()}-{secrets.token_hex(3)}"
        self.directory = Path(tempfile.mkdtemp(prefix="beszel-supervisor-test-"))
        self.started = False
        self.checks = []
        self.durations = {}
        self.versions = {}
        self.apps = sorted(path.parent.name for path in ROOT.glob("beszel_*/config.yaml"))
        self.slugs = {app: "local_" + config_value(app, "slug") for app in self.apps}

    # -- plumbing ---------------------------------------------------------

    def run(self, *command, input=None, check=True):
        result = subprocess.run(list(map(str, command)), input=input, text=True, capture_output=True)
        if check and result.returncode:
            raise RuntimeError(f"{command[0]} {command[1]} failed: {(result.stderr or result.stdout)[-1500:]}")
        return result

    def inside(self, *command, input=None, check=True):
        """Run a command in the devcontainer, next to its private Docker daemon."""
        return self.run("docker", "exec", "-i", self.name, *command, input=input, check=check)

    def api(self, method, path, payload=None):
        command = ["docker", "exec", "-i", "-e", "API_PATH=" + path, "hassio_cli", "sh", "-c", API_CALL, "sh", method]
        if payload is not None:
            command.append("body")
        output = self.inside(*command, input=json.dumps(payload) if payload is not None else None).stdout
        try:
            response = json.loads(output)
        except ValueError:
            raise RuntimeError(f"{method} {path} returned no JSON: {output[:300]}") from None
        if response.get("result") != "ok":
            raise RuntimeError(f"{method} {path} failed: {response.get('message')}")
        return response.get("data", {})

    def info(self, app):
        return self.api("GET", f"/addons/{self.slugs[app]}/info")

    def container(self, app):
        # Older Supervisors prefix the container "addon_", newer ones "app_".
        names = self.inside("docker", "ps", "-a", "--format", "{{.Names}}").stdout.split()
        return next(name for name in names if name.endswith("_" + self.slugs[app]))

    def app_exec(self, app, *command, check=True):
        return self.inside("docker", "exec", self.container(app), *command, check=check)

    def app_log(self, app):
        result = self.inside("docker", "logs", "--tail", "200", self.container(app), check=False)
        return result.stdout + result.stderr

    def check(self, title, condition):
        if not condition:
            raise AssertionError(title)
        self.checks.append(title)
        print("PASS " + title, flush=True)

    def wait(self, title, condition, timeout=120):
        started = time.monotonic()
        last_error = "condition not satisfied"
        while time.monotonic() - started < timeout:
            try:
                result = condition()
                if result:
                    self.checks.append(title)
                    waited = time.monotonic() - started
                    print("PASS " + title + (f" ({waited:.0f}s)" if waited >= 10 else ""), flush=True)
                    return result
            except Exception as error:
                last_error = str(error)[:300]
            time.sleep(2)
        raise RuntimeError(f"{title} timed out ({last_error})")

    def timed(self, name, action):
        started = time.monotonic()
        try:
            return action()
        finally:
            self.durations[name] = round(time.monotonic() - started)
            print(f"TIME {name} {self.durations[name]}s", flush=True)

    # -- the apps as the Supervisor sees them -----------------------------

    def stage(self, app, legacy=False):
        """Copy one app into the Supervisor's local app folder.

        `image:` is removed, so the Supervisor builds this checkout instead of
        pulling a published release. The legacy Bridge keeps its line: that
        release is pulled exactly as an existing user has it.
        """
        target = self.directory / ("legacy-" + app if legacy else app)
        if target.exists():
            shutil.rmtree(target)
        target.mkdir(parents=True)
        if legacy:
            config = self.run("git", "-C", ROOT, "show", f"{LEGACY_BRIDGE_TAG}:{app}/config.yaml").stdout
            (target / "config.yaml").write_text(config)
        else:
            # Tracked and new files only. Ignored local files such as a
            # developer's .env never enter the lab.
            listed = self.run("git", "-C", ROOT, "ls-files", "-co", "--exclude-standard", "-z", "--", app).stdout
            for name in filter(None, listed.split("\0")):
                source = ROOT / name
                if not source.is_file():
                    continue
                destination = target / Path(name).relative_to(app)
                destination.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(source, destination)
            config = target / "config.yaml"
            config.write_text(re.sub(r"^image:.*\n", "", config.read_text(), flags=re.M))
        local = "/mnt/supervisor/apps/local/beszel/" + app
        self.inside("rm", "-rf", local)
        self.inside("mkdir", "-p", "/mnt/supervisor/apps/local/beszel")
        self.run("docker", "cp", target, f"{self.name}:{local}")

    def ensure_legacy_tag(self):
        if self.run("git", "-C", ROOT, "rev-parse", "-q", "--verify", "refs/tags/" + LEGACY_BRIDGE_TAG, check=False).returncode == 0:
            return
        # A shallow CI checkout has no tags. Fetch only the one this needs.
        fetched = self.run("git", "-C", ROOT, "fetch", "--quiet", "--depth", "1", "origin",
                           f"refs/tags/{LEGACY_BRIDGE_TAG}:refs/tags/{LEGACY_BRIDGE_TAG}", check=False)
        if fetched.returncode:
            raise RuntimeError(f"Tag {LEGACY_BRIDGE_TAG} is not available. Run: git fetch origin tag {LEGACY_BRIDGE_TAG}")

    # -- stages -----------------------------------------------------------

    def start(self):
        self.ensure_legacy_tag()
        # On a host with AppArmor the devcontainer confines the Supervisor with
        # Home Assistant's own profile, as Home Assistant OS does.
        confinement = ["-e", "SUPERVISOR_UNCONFINED=1"] if self.args.unconfined else []
        self.run("docker", "run", "-d", "--name", self.name, "--privileged", "--label", "beszel-test=supervisor",
                 "-e", "SUPERVISOR_CHANNEL=" + self.args.channel, *confinement,
                 "--mount", "type=volume,target=/var/lib/docker", "--mount", "type=volume,target=/var/lib/containerd",
                 "--mount", "type=volume,target=/mnt/supervisor", "--tmpfs", "/tmp", self.args.image)
        self.started = True
        self.wait("devcontainer starts its private Docker daemon", lambda: self.inside("docker", "info", check=False).returncode == 0)
        self.arch = self.inside("get_arch", "ha").stdout.strip()
        for app in self.apps:
            self.stage(app, legacy=app == "beszel_bridge")
        self.run("docker", "cp", ROOT / "repository.json", f"{self.name}:/mnt/supervisor/apps/local/beszel/repository.json")
        self.run("docker", "exec", "-d", self.name, "bash", "-c", "supervisor_run > /var/log/supervisor_run.log 2>&1")
        self.wait("Supervisor finishes its setup", lambda: self.api("GET", "/supervisor/ping") is not None, timeout=900)
        supervisor = self.api("GET", "/supervisor/info")
        self.versions = {"supervisor": supervisor["version"], "channel": supervisor["channel"], "arch": self.arch}
        print(f"Supervisor {supervisor['version']} ({supervisor['channel']}) on {self.arch}", flush=True)
        resolution = self.api("GET", "/resolution/info")
        self.check("Supervisor reports a healthy system", not resolution.get("unhealthy"))

    def store_checks(self):
        self.api("POST", "/store/reload")
        store = {entry["slug"]: entry for entry in self.api("GET", "/store/addons")["addons"]}
        missing = [app for app in self.apps if self.slugs[app] not in store]
        # The Supervisor drops an app whose config.yaml it cannot validate.
        self.check("Supervisor accepts every app's config.yaml", not missing)
        for app in self.apps:
            expected = LEGACY_BRIDGE_TAG.removeprefix("v") if app == "beszel_bridge" else config_value(app, "version")
            entry = store[self.slugs[app]]
            assert entry["version_latest"] == expected, f"{app}: store shows {entry['version_latest']}, expected {expected}"
            assert entry["available"] == (self.arch in config_arches(app)), f"{app}: wrong availability on {self.arch}"
        self.checks.append("store lists each app with its version and architecture support")
        print("PASS " + self.checks[-1], flush=True)

    def bridge_upgrade_checks(self):
        app, slug = "beszel_bridge", self.slugs["beszel_bridge"]
        legacy_version = LEGACY_BRIDGE_TAG.removeprefix("v")
        self.api("POST", f"/store/addons/{slug}/install")
        self.api("POST", f"/addons/{slug}/options", {"options": LEGACY_BRIDGE_OPTIONS})
        self.api("POST", f"/addons/{slug}/start")
        self.wait(f"published Bridge {legacy_version} starts with options saved in the Supervisor",
                  lambda: self.info(app)["state"] == "started"
                  and json.loads(self.app_exec(app, "cat", "/data/options.json").stdout)["hub_url"] == LEGACY_BRIDGE_OPTIONS["hub_url"])

        self.stage(app)
        self.api("POST", "/store/reload")
        current = config_value(app, "version")
        offered = self.info(app)
        self.check("Supervisor offers this checkout as a Bridge update",
                   offered["update_available"] and offered["version_latest"] == current)
        self.api("POST", f"/store/addons/{slug}/update", {"backup": False})
        self.wait("updated Bridge starts", lambda: self.info(app)["state"] == "started" and self.info(app)["version"] == current)

        def imported():
            settings = json.loads(self.app_exec(app, "cat", "/data/bridge-settings.json").stdout)
            config = settings["config"]
            return (settings["legacy_imported"] is True
                    and all(config[key] == LEGACY_BRIDGE_OPTIONS[key] for key in
                            ("hub_url", "hub_email", "hub_password", "mqtt_source", "mqtt_host", "mqtt_port", "poll_interval"))
                    and settings)

        settings = self.wait("update imports the options the Supervisor no longer writes", imported)
        self.check("Supervisor writes empty options for an app without a schema",
                   json.loads(self.app_exec(app, "cat", "/data/options.json").stdout) == {})
        # The import depends on this. Without it an upgrade would start unconfigured.
        self.check("Supervisor still returns the stored options to the app itself",
                   self.info(app)["options"].get("hub_url") == LEGACY_BRIDGE_OPTIONS["hub_url"])
        self.check("Bridge liveness passes while its Hub is unreachable",
                   self.app_exec(app, "/usr/local/bin/bridge", "health", check=False).returncode == 0)
        self.check("Supervisor assigns the Bridge an Ingress address", self.info(app)["ingress_url"].startswith("/api/hassio_ingress/"))
        address = self.inside("docker", "inspect", self.container(app), "--format",
                              "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}").stdout.strip()
        direct = self.inside("curl", "-s", "-o", "/dev/null", "-w", "%{http_code}", f"http://{address}:8099/").stdout
        self.check("Bridge web interface refuses a request that bypasses Ingress", direct == "403")

        self.api("POST", f"/addons/{slug}/restart")
        self.wait("imported settings survive a restart", lambda: self.info(app)["state"] == "started"
                  and json.loads(self.app_exec(app, "cat", "/data/bridge-settings.json").stdout)["revision"] == settings["revision"])
        log = self.app_log(app)
        assert LEGACY_BRIDGE_OPTIONS["hub_password"] not in log, "Bridge log contains its Hub password"
        self.checks.append("Bridge log omits the imported password")

    def agent_checks(self, app):
        slug = self.slugs[app]
        self.api("POST", f"/store/addons/{slug}/install")
        rejected = self.api("POST", f"/addons/{slug}/options/validate", {"key": TEST_KEY, "environment_vars": "x", "custom_volumes": []})
        self.check(f"{app}: Supervisor rejects malformed options", rejected["valid"] is False)
        # No hub_url and no token: both are optional, for SSH-only Agents.
        options = {"key": TEST_KEY, "environment_vars": [{"name": "LOG_LEVEL", "value": "debug"}], "custom_volumes": []}
        accepted = self.api("POST", f"/addons/{slug}/options/validate", options)
        self.check(f"{app}: Supervisor accepts options without hub_url and token", accepted["valid"] is True)
        self.api("POST", f"/addons/{slug}/options", {"options": options, "watchdog": True})
        self.api("POST", f"/addons/{slug}/start")
        self.wait(f"{app}: starts in SSH-only mode", lambda: self.info(app)["state"] == "started"
                  and "SSH-only mode" in self.app_log(app) and "Starting SSH server" in self.app_log(app))
        self.check(f"{app}: health command passes before any Hub connects",
                   self.app_exec(app, "/usr/local/bin/agent", "health", check=False).returncode == 0)
        # The app reads the watchdog setting from the Supervisor, then serves
        # the address the Supervisor polls. It uses the host network.
        self.wait(f"{app}: serves the Supervisor watchdog address",
                  lambda: self.inside("curl", "-s", "-o", "/dev/null", "-w", "%{http_code}",
                                      "http://127.0.0.1:45877/cgi-bin/health").stdout == "200", timeout=60)
        # Every variant listens on the same host ports.
        self.api("POST", f"/addons/{slug}/stop")

    def hub_checks(self):
        app, slug = "beszel_hub", self.slugs["beszel_hub"]
        self.api("POST", f"/store/addons/{slug}/install")
        self.api("POST", f"/addons/{slug}/options", {"options": {"app_url": "https://beszel.example.com", "environment_vars": []}})
        self.api("POST", f"/addons/{slug}/start")
        self.wait("Hub serves its API on the published port", lambda: self.inside(
            "curl", "-s", "-o", "/dev/null", "-w", "%{http_code}", "http://127.0.0.1:8090/api/health").stdout == "200")
        self.check("Hub reads app_url from the Supervisor", "App URL: https://beszel.example.com" in self.app_log(app))
        self.check("Supervisor assigns the Hub an Ingress address", self.info(app)["ingress_url"].startswith("/api/hassio_ingress/"))

    # -- reporting --------------------------------------------------------

    def diagnostics(self):
        if not self.started:
            return
        log = self.inside("sh", "-c", "grep -E 'ERROR|CRITICAL' /var/log/supervisor_run.log | tail -n 25", check=False).stdout
        print("Supervisor errors:\n" + (log or "  none logged\n"), flush=True)
        names = self.inside("docker", "ps", "-a", "--format", "{{.Names}}", check=False).stdout.split()
        for name in names:
            if "_local_beszel" in name:
                result = self.inside("docker", "logs", "--tail", "25", name, check=False)
                print(f"{name}:\n{result.stdout}{result.stderr}", flush=True)

    def close(self):
        if self.args.keep and self.started:
            print(f"Lab left running. Open a shell with: docker exec -it {self.name} bash\n"
                  f"Remove it with: docker rm -fv {self.name}", flush=True)
        elif self.started:
            # -v also removes the private Docker daemon's volumes.
            subprocess.run(["docker", "rm", "-fv", self.name], capture_output=True)
        shutil.rmtree(self.directory, ignore_errors=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--channel", default="stable", choices=("stable", "beta", "dev"),
                        help="Supervisor release channel (default: stable, what most installs run)")
    parser.add_argument("--all-agents", action="store_true", help="Install and start every Agent variant this machine supports")
    parser.add_argument("--image", default=DEVCONTAINER, help="Home Assistant app devcontainer image")
    parser.add_argument("--unconfined", action="store_true",
                        help="Run the Supervisor without its AppArmor profile, for a host that cannot load it")
    parser.add_argument("--keep", action="store_true", help="Leave the lab running for inspection")
    parser.add_argument("--report", type=Path, default=ROOT / ".artifacts/supervisor/report.json")
    args = parser.parse_args()
    if subprocess.run(["docker", "info"], capture_output=True).returncode:
        sys.exit("Docker is not running.")
    lab = Lab(args)
    report = {"devcontainer": args.image}
    try:
        lab.timed("supervisor", lab.start)
        lab.timed("store", lab.store_checks)
        lab.timed("bridge_upgrade", lab.bridge_upgrade_checks)
        agents = [app for app in lab.apps if app.startswith("beszel_agent") and lab.arch in config_arches(app)]
        for app in agents if args.all_agents else ["beszel_agent"]:
            lab.timed(app, lambda: lab.agent_checks(app))
        lab.timed("hub", lab.hub_checks)
        print(f"PASS {len(lab.checks)} real Supervisor checks", flush=True)
    except Exception as error:
        report["failure"] = f"{type(error).__name__}: {error}"[:500]
        lab.diagnostics()
        raise
    finally:
        report.update(lab.versions, tested_at_utc=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                      checks=lab.checks, seconds=lab.durations)
        args.report.parent.mkdir(parents=True, exist_ok=True)
        args.report.write_text(json.dumps(report, indent=2) + "\n")
        lab.close()


if __name__ == "__main__":
    main()
