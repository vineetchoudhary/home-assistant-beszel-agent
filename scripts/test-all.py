#!/usr/bin/env python3
"""Run the test suites side by side and summarize them.

  ./scripts/test-all.py            every suite a release depends on
  ./scripts/test-all.py --quick    a few minutes: static checks, one Agent and a short Bridge lab
  ./scripts/test-all.py --full     also repeat the Bridge lab for each older tested Hub version
  ./scripts/test-all.py bridge supervisor    only the named suites

Each suite is one of the commands in docs/TESTING.md. They use separate
containers, networks and ports, so they can run at the same time. Output goes
to .artifacts/tests/<suite>.log and the end of a failing log is printed.
"""

import argparse
from concurrent.futures import ThreadPoolExecutor, as_completed
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import threading
import time


ROOT = Path(__file__).resolve().parent.parent
LOGS = ROOT / ".artifacts/tests"
# These start no container. The static checks skip linters that are not installed.
WITHOUT_DOCKER = {"release", "ci-runners", "web-forms", "static"}
PYTHON = sys.executable
RUNNING = {}
LOCK = threading.Lock()
STOPPING = threading.Event()


def suites(mode):
    pinned = (ROOT / "beszel_hub/beszel_version").read_text().strip()
    reports = ".artifacts/bridge"
    # Checks that need no containers of their own, or only a few small ones.
    light = {
        "release": [PYTHON, "-B", "scripts/test-release-workflow.py"],
        "ci-runners": [PYTHON, "-B", "scripts/test-ci-runners.py"],
        "agent-keys": [PYTHON, "scripts/test-agent-keys.py"],
    }
    modules = os.environ.get("BESZEL_BRIDGE_UI_TEST_MODULES")
    if modules and shutil.which("node"):
        light["web-forms"] = ["node", "--test", "scripts/test-bridge-web.cjs"]
    if mode == "quick":
        return light | {
            "static": ["./scripts/test-apps.sh", "--static"],
            "hub-agent": ["./scripts/test-e2e.sh"],
            "bridge": [PYTHON, "scripts/test-bridge-e2e.py", "--build", "--quick", "--web-interface",
                       "--report", reports + "/report.json"],
        }
    selected = light | {
        # Static checks run first inside this one.
        "apps": ["./scripts/test-apps.sh", "--supervisor"],
        "hub-agents": ["./scripts/test-e2e.sh", "--all-agents"],
        "multi-hub": ["./scripts/test-e2e.sh", "--multi-hub"],
        "bridge": [PYTHON, "scripts/test-bridge-e2e.py", "--build", "--web-interface",
                   "--report", reports + "/report.json"],
        "bridge-standalone": [PYTHON, "scripts/test-bridge-standalone.py", "--build"],
        "supervisor": [PYTHON, "scripts/test-supervisor.py", "--all-agents"],
    }
    if mode == "full":
        tested = json.loads((ROOT / "beszel_bridge/compatibility.json").read_text())["tested_hub_versions"]
        for hub in tested:
            if hub != pinned:
                # Each Hub version needs its own image tag to build at the same time.
                selected["bridge-hub-" + hub] = [
                    PYTHON, "scripts/test-bridge-e2e.py", "--build", "--hub-version", hub,
                    "--hub-image", "beszel-bridge-hub-dev:" + hub, "--report", f"{reports}/report-{hub}.json"]
    return selected


def run_suite(name, command):
    if STOPPING.is_set():
        return name, None, 0
    log = LOGS / (name + ".log")
    started = time.monotonic()
    print(f"START {name}", flush=True)
    with log.open("w") as output:
        # Its own process group, so an interrupt reaches the suite's cleanup trap.
        process = subprocess.Popen(command, cwd=ROOT, stdout=output, stderr=subprocess.STDOUT,
                                   stdin=subprocess.DEVNULL, start_new_session=True,
                                   env=dict(os.environ, PYTHONUNBUFFERED="1"))
        with LOCK:
            RUNNING[name] = process
        code = process.wait()
        with LOCK:
            RUNNING.pop(name, None)
    seconds = round(time.monotonic() - started)
    if STOPPING.is_set():
        return name, None, seconds
    print(f"{'PASS ' if code == 0 else 'FAIL '} {name} ({seconds}s)", flush=True)
    return name, code, seconds


def stop_running():
    STOPPING.set()
    with LOCK:
        processes = list(RUNNING.values())
    for process in processes:
        try:
            os.killpg(process.pid, signal.SIGINT)
        except ProcessLookupError:
            pass


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    scope = parser.add_mutually_exclusive_group()
    scope.add_argument("--quick", action="store_const", const="quick", dest="mode", help="Short feedback run")
    scope.add_argument("--full", action="store_const", const="full", dest="mode", help="Add the older Hub versions")
    parser.add_argument("--jobs", type=int, default=4, help="Suites to run at once (default: 4)")
    parser.add_argument("--list", action="store_true", help="Print the suites and their commands, then exit")
    parser.add_argument("suite", nargs="*", help="Only these suites")
    args = parser.parse_args()
    available = suites(args.mode or "default")
    unknown = [name for name in args.suite if name not in available]
    if unknown:
        parser.error(f"Unknown suite: {', '.join(unknown)}. Choose from: {', '.join(available)}")
    selected = {name: available[name] for name in (args.suite or available)}
    if args.list:
        for name, command in selected.items():
            print(f"{name:20} {' '.join(Path(part).name if part == PYTHON else part for part in command)}")
        return 0
    if args.jobs < 1:
        parser.error("--jobs must be at least 1")
    if not WITHOUT_DOCKER.issuperset(selected) and subprocess.run(["docker", "info"], capture_output=True).returncode:
        free = " ".join(name for name in suites("quick") if name in WITHOUT_DOCKER)
        sys.exit(f"Docker is not running. Without it, run ./scripts/test-all.py --quick {free}")
    if "web-forms" not in available:
        print("SKIP  web-forms (set BESZEL_BRIDGE_UI_TEST_MODULES, see docs/TESTING.md)", flush=True)

    LOGS.mkdir(parents=True, exist_ok=True)
    started = time.monotonic()
    results = {}
    signal.signal(signal.SIGTERM, lambda *_: stop_running())
    with ThreadPoolExecutor(max_workers=args.jobs) as pool:
        # The longest suites start first, so the short ones fill in around them.
        order = sorted(selected, key=lambda name: not name.startswith(("bridge", "supervisor")))
        futures = [pool.submit(run_suite, name, selected[name]) for name in order]
        try:
            for future in as_completed(futures):
                name, code, seconds = future.result()
                results[name] = (code, seconds)
        except KeyboardInterrupt:
            print("\nStopping the running suites so they can clean up...", flush=True)
            stop_running()

    failed = [name for name, (code, _) in results.items() if code not in (0, None)]
    for name in failed:
        lines = (LOGS / (name + ".log")).read_text(errors="replace").splitlines()
        print(f"\n---- {name}: end of {(LOGS / (name + '.log')).relative_to(ROOT)} ----")
        print("\n".join(lines[-25:]))
    stopped = STOPPING.is_set()
    passed = sum(1 for code, _ in results.values() if code == 0)
    print(f"\n{passed} of {len(selected)} suites passed in {round(time.monotonic() - started)}s"
          + (", stopped early" if stopped else "") + (", failed: " + ", ".join(failed) if failed else ""), flush=True)
    return 1 if failed or stopped else 0


if __name__ == "__main__":
    sys.exit(main())
