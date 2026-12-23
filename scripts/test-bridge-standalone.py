#!/usr/bin/env python3
"""Verify standalone Docker setup and real Hub -> MQTT -> Home Assistant flows.

All containers, volumes and ports belong to a new disposable lab. No existing
Bridge is stopped, reconfigured or connected to this lab's MQTT broker.
"""
import argparse
import http.cookiejar
import importlib.util
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parent.parent
spec = importlib.util.spec_from_file_location("bridge_e2e", ROOT / "scripts/test-bridge-e2e.py")
e2e = importlib.util.module_from_spec(spec)
spec.loader.exec_module(e2e)


class Browser:
    def __init__(self, base):
        self.base, self.csrf = base, ""
        self.cookies = http.cookiejar.CookieJar()
        self.client = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.cookies))

    def request(self, path, payload=None, method=None, csrf=None, headers=None):
        request_headers = dict(headers or {})
        data = None
        if payload is not None:
            data = json.dumps(payload).encode()
            request_headers.update({"Content-Type": "application/json", "X-CSRF-Token": self.csrf if csrf is None else csrf})
        request = urllib.request.Request(self.base + path, data=data, headers=request_headers, method=method)
        try:
            response = self.client.open(request, timeout=35)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            return response.status, json.load(response)

    def login(self, password):
        status, _ = self.request("/api/login", {"username": "admin", "password": password}, csrf="login")
        assert status == 200, "standalone login failed"
        status, session = self.request("/api/session")
        assert status == 200, "authenticated session unavailable"
        self.csrf = session["csrf"]


class StandaloneLab(e2e.Lab):
    def __init__(self, args):
        super().__init__(args)
        self.password = secrets.token_urlsafe(24)
        self.password_file = self.directory / "web_password"
        self.password_file.write_text(self.password + "\n")
        # Parent directory is private. The container's unprivileged user must
        # be able to read the single mounted secret, as with Compose secrets.
        self.password_file.chmod(0o444)

    def build(self):
        hub_source = self.directory / "hub-source"
        shutil.copytree(ROOT / "beszel_hub", hub_source)
        (hub_source / "beszel_version").write_text(self.args.hub_version + "\n")
        e2e.pin_checksums(self.args.hub_version, hub_source)
        for name, image, source, extra in [("standalone", self.args.image, ROOT / "beszel_bridge", ["--target", "standalone"]), ("hub", self.args.hub_image, hub_source, [])]:
            version = re.search(r'^version: "([^"]+)"', (source / "config.yaml").read_text(), re.M)[1]
            result = subprocess.run(["docker", "build", "--progress=plain", "--build-arg", "BUILD_FROM=ghcr.io/home-assistant/base:latest", "--build-arg", "BUILD_VERSION=" + version, *extra, "-t", image, str(source)], text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
            if result.returncode:
                log = ROOT / ".artifacts/bridge/standalone" / (name + "-build.log")
                log.parent.mkdir(parents=True, exist_ok=True)
                log.write_text(result.stdout)
                raise RuntimeError(name + " build failed; see " + str(log))
            print("PASS built " + name + " image", flush=True)

    def runtime_options(self):
        return ["--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "-e", "BESZEL_BRIDGE_WEB_PASSWORD_FILE=/run/secrets/web_password", "-v", f"{self.password_file}:/run/secrets/web_password:ro", "-p", "127.0.0.1::8099"]

    def start_bridge(self):
        # Only this new disposable directory is initialized. Never mount the
        # interactive Bridge's private data into an additional collector.
        self.docker("run", "--rm", "--user", "0:0", "--entrypoint", "sh", "-v", f"{self.bridge_dir}:/data", self.args.image, "-c", "chown -R 10001:10001 /data")
        self.bridge = self.start("bridge", self.args.image, "--network-alias", "bridge", *self.runtime_options(), "-v", f"{self.bridge_dir}:/data")
        self.bridge_url = "http://127.0.0.1:" + self.port(self.bridge, "8099/tcp")

    def setup_checks(self):
        result = subprocess.run(["docker", "run", "--rm", self.args.image], text=True, capture_output=True)
        assert result.returncode != 0 and "requires a web password" in result.stderr, "image started without a login password"
        self.checks.append("standalone image refuses startup without a web password")
        setup = self.start("setup", self.args.image, *self.runtime_options())
        browser = Browser("http://127.0.0.1:" + self.port(setup, "8099/tcp"))
        self.wait("standalone setup opens without Supervisor", lambda: browser.request("/api/auth")[0] == 200)
        for path in ("session", "settings", "state", "diagnostics"):
            assert browser.request("/api/" + path, headers={"X-Forwarded-For": "172.30.32.2"})[0] == 401, "API bypassed login"
        assert browser.request("/api/login", {"username": "admin", "password": "wrong"}, csrf="login")[0] == 401
        assert browser.request("/api/login", {"username": "admin", "password": self.password}, csrf="login", headers={"Origin": "https://other.example"})[0] == 403
        browser.login(self.password)
        _, settings = browser.request("/api/settings")
        _, state = browser.request("/api/state")
        assert not state["configured"] and settings["config"]["mqtt_source"] == "manual"
        assert browser.request("/api/settings", {}, method="PUT", csrf="wrong")[0] == 403
        config = settings["config"] | {"hub_url": "http://127.0.0.1:1", "hub_email": "reader@example.test", "hub_password": "test-only-hub-password", "mqtt_host": "127.0.0.1", "poll_interval": 45}
        status, saved = browser.request("/api/settings", {"revision": settings["revision"], "config": config}, method="PUT")
        assert status == 200 and saved["hub_password_set"] and saved["config"]["hub_password"] == "", "settings did not save privately"
        assert self.docker("exec", setup, "id", "-u") == "10001", "image runs as root"
        assert self.docker("exec", setup, "stat", "-c", "%a", "/data/bridge-settings.json") == "600", "settings are not private"
        self.docker("exec", setup, "/usr/local/bin/bridge", "health")
        self.checks.append("password login, API isolation, CSRF, non-root user and private persistent settings")
        self.docker("restart", setup)
        # Docker can assign a different ephemeral host port on restart.
        browser.base = "http://127.0.0.1:" + self.port(setup, "8099/tcp")
        self.wait("standalone restarts with saved settings", lambda: browser.request("/api/auth")[0] == 200)
        assert browser.request("/api/settings")[0] == 401, "restart retained old login session"
        browser.login(self.password)
        _, saved = browser.request("/api/settings")
        assert saved["config"]["poll_interval"] == 45 and saved["hub_password_set"]
        assert browser.request("/api/logout", {}, method="POST")[0] == 200
        assert browser.request("/api/settings")[0] == 401, "logout retained an active session"
        self.checks.append("restart persistence and session invalidation on restart and logout")

    def direct_ha_checks(self):
        browser = Browser(self.bridge_url)
        browser.login(self.password)
        _, settings = browser.request("/api/settings")
        baseline = self.snapshot()
        disabled = [entity for entity in baseline["entities"] if entity["disabled_by"] == "integration" and entity["unique_id"].startswith(self.namespace + "_" + self.system_id + "_")]
        assert len(disabled) >= 2, "baseline needs optional entities"
        user_choice = disabled.pop()["unique_id"].removeprefix(self.namespace + "_" + self.system_id + "_")
        baseline = self.snapshot(disable_key=user_choice)
        identities = {entity["unique_id"]: entity["entity_id"] for entity in baseline["entities"]}
        cpu_id = identities[self.namespace + "_" + self.system_id + "_cpu_usage"]

        def history(seed=False):
            command = ["exec", self.ha, "python", "/repo/scripts/bridge-ha-history.py", "--entity-id", cpu_id]
            if seed: command.append("--seed")
            return json.loads(self.docker(*command))

        self.wait("standalone Recorder fixture is committed", lambda: history(seed=True))
        config = settings["config"] | {"home_assistant_url": "http://ha:8123", "home_assistant_token": self.ha_token, "enable_all_entities": True, "history_retention_days": 2, "poll_interval": 15}
        request = {"revision": settings["revision"], "config": config}
        status, tests = browser.request("/api/test", request)
        assert status == 200 and all(item["ok"] for item in tests.values()) and "home_assistant" in tests, "direct connection test failed"
        assert any(entity["disabled_by"] == "integration" for entity in self.snapshot()["entities"]), "connection test modified entity registry"
        status, saved = browser.request("/api/settings", request, method="PUT")
        assert status == 200 and saved["home_assistant_token_set"] and saved["config"]["home_assistant_token"] == "", "Home Assistant token not protected"
        self.wait("standalone direct API enables existing optional entities", lambda: all(next(entity for entity in self.snapshot()["entities"] if entity["unique_id"] == target["unique_id"])["disabled_by"] is None for target in disabled), timeout=120)
        def retained():
            rows = history()
            return rows["owned_old"] == rows["owned_middle"] == 0 and rows["owned_recent"] == rows["unrelated_old"] == 1
        self.wait("standalone direct API purges only old owned history", retained, timeout=120)
        after = self.snapshot()
        assert next(entity for entity in after["entities"] if entity["unique_id"].endswith("_" + user_choice))["disabled_by"] == "user", "explicit user disable changed"
        assert all(identities[entity["unique_id"]] == entity["entity_id"] for entity in after["entities"] if entity["unique_id"] in identities), "entity IDs changed"
        # Blank secrets must preserve the saved tokens during unrelated edits.
        saved["config"]["poll_interval"] = 30
        status, changed = browser.request("/api/settings", {"revision": saved["revision"], "config": saved["config"]}, method="PUT")
        assert status == 200 and changed["home_assistant_token_set"] and changed["hub_password_set"]
        self.docker("restart", self.bridge)
        browser.base = self.bridge_url = "http://127.0.0.1:" + self.port(self.bridge, "8099/tcp")
        self.wait("standalone live readings recover after restart", self.metric_ready)
        self.wait("standalone retained token reconnects to direct Home Assistant API", lambda: self.status()["hub_connected"] and self.status()["mqtt_connected"])
        browser.login(self.password)
        _, saved = browser.request("/api/settings")
        status, tests = browser.request("/api/test", {"revision":saved["revision"],"config":saved["config"]})
        assert status == 200 and tests["home_assistant"]["ok"], "persisted API token did not reconnect"
        self.checks.append("direct API retains entity IDs, explicit disables, recent/unrelated history and blank saved secrets")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", default="beszel-bridge-standalone:e2e")
    parser.add_argument("--hub-image", default="beszel-bridge-standalone-hub:e2e")
    parser.add_argument("--hub-version", default=(ROOT / "beszel_hub/beszel_version").read_text().strip())
    parser.add_argument("--build", action="store_true")
    parser.add_argument("--report", type=Path, default=ROOT / ".artifacts/bridge/standalone/report.json")
    args = parser.parse_args()
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9.-]+)?", args.hub_version):
        parser.error("Expected a Hub release version")
    args.keep, args.capture_fixtures = False, None
    lab = StandaloneLab(args)
    try:
        if args.build: lab.timed("build", lab.build)
        lab.timed("hub_agent_bridge", lab.prepare)
        lab.timed("setup", lab.setup_checks)
        lab.timed("home_assistant", lab.setup_ha)
        lab.timed("direct_api", lab.direct_ha_checks)
        report = {"image_id": lab.docker("image", "inspect", args.image, "--format", "{{.Id}}"), "architecture": lab.docker("image", "inspect", args.image, "--format", "{{.Architecture}}"), "hub_version": args.hub_version, "tested_at_utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "checks": lab.checks, "seconds": lab.durations}
        args.report.parent.mkdir(parents=True, exist_ok=True)
        args.report.write_text(json.dumps(report, indent=2) + "\n")
        print(f"PASS {len(lab.checks)} standalone checks", flush=True)
    except Exception:
        # Preserve only this lab's sanitized Bridge logs, never its secrets or
        # Docker environment inspection, before removing disposable containers.
        diagnostics = []
        for container in lab.containers:
            if container.endswith(("-bridge", "-setup")):
                result = subprocess.run(["docker","logs","--tail","40",container],text=True,capture_output=True)
                diagnostics.append(container + "\n" + result.stdout + result.stderr)
                diagnostics.append(lab.docker("inspect",container,"--format","{{.State.Status}} {{json .NetworkSettings.Ports}}"))
        log = args.report.parent / "failure.log"
        log.parent.mkdir(parents=True, exist_ok=True)
        log.write_text("\n".join(diagnostics))
        raise
    finally:
        lab.close()


if __name__ == "__main__":
    main()
