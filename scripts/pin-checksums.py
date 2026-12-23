#!/usr/bin/env python3
"""Pin the SHA-256 digests of the Beszel release assets that each app installs.

  ./scripts/pin-checksums.py 0.21.2 beszel_agent beszel_hub    write beszel_sha256
  ./scripts/pin-checksums.py --check beszel_agent beszel_hub   verify it, offline

The Dockerfiles refuse an asset that does not match its digest. Which assets an
app installs is read from its Dockerfile. An app that already pins the version
is left alone, so only a new version needs the network. Every digest is known
before the first file changes.
"""

import argparse
import json
import os
from pathlib import Path
import re
import sys
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen


FILENAME = "beszel_sha256"
# GitHub computes these digests when an asset is uploaded. Tests use a local copy.
RELEASE_API = os.environ.get("BESZEL_RELEASE_API", "https://api.github.com/repos/henrygd/beszel/releases/tags/v")
RELEASE_ARCH = {"amd64": "amd64", "aarch64": "arm64"}


def installed_assets(directory):
    """The release assets an app's Dockerfile downloads on its architectures."""
    arches = re.findall(r"^  - (amd64|aarch64)$", (directory / "config.yaml").read_text(), re.M)
    names = re.findall(r"beszel(?:-agent)?_linux_[\w${}]+\.tar\.gz", (directory / "Dockerfile").read_text())
    assets = {name.replace("${BESZEL_ARCH}", RELEASE_ARCH[arch]) for name in names for arch in arches}
    assets |= {name for name in names if "$" not in name}
    if not assets:
        raise ValueError(f"{directory}: found no Beszel release asset in its Dockerfile")
    return sorted(assets)


def pinned(directory):
    """The version and digests an app currently pins, or nothing."""
    path = directory / FILENAME
    if not path.is_file():
        return "", {}
    header, _, body = path.read_text().partition("\n")
    version = re.fullmatch(r"# Beszel ([0-9.]+)", header)
    lines = [re.fullmatch(r"([0-9a-f]{64})  (\S+)", line) for line in body.splitlines()]
    if not version or not all(lines):
        raise ValueError(f"{path} is malformed")
    return version[1], {line[2]: line[1] for line in lines}


def release_digests(version):
    headers = {"Accept": "application/vnd.github+json", "User-Agent": "beszel-checksums"}
    token = os.environ.get("GITHUB_TOKEN")
    if token and RELEASE_API.startswith("https://api.github.com/"):
        headers["Authorization"] = "Bearer " + token
    for attempt in range(3):
        try:
            with urlopen(Request(RELEASE_API + version, headers=headers), timeout=30) as response:
                assets = json.load(response)["assets"]
            break
        except URLError as error:
            missing = isinstance(error, HTTPError) and error.code < 500
            if missing or attempt == 2:
                raise ValueError(f"cannot read Beszel release v{version} ({error})") from None
            time.sleep(attempt + 1)
    digests = {}
    for asset in assets:
        digest = re.fullmatch(r"sha256:([0-9a-f]{64})", asset.get("digest") or "")
        if digest:
            digests[asset["name"]] = digest[1]
    return digests


def pin(version, directories):
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", version):
        raise ValueError(f"not a Beszel version: {version}")
    assets = {directory: installed_assets(directory) for directory in directories}
    stale = [directory for directory in directories
             if pinned(directory)[0] != version or sorted(pinned(directory)[1]) != assets[directory]]
    if not stale:
        print(f"Checksums of Beszel {version} are already pinned")
        return
    digests = release_digests(version)
    missing = sorted({name for directory in stale for name in assets[directory]} - digests.keys())
    if missing:
        raise ValueError(f"Beszel release v{version} has no SHA-256 for {', '.join(missing)}")
    for directory in stale:
        temporary = directory / (FILENAME + ".new")
        try:
            temporary.write_text(f"# Beszel {version}\n" + "".join(
                f"{digests[name]}  {name}\n" for name in assets[directory]))
            temporary.replace(directory / FILENAME)
        finally:
            temporary.unlink(missing_ok=True)
        print(f"Pinned the checksums of Beszel {version} in {directory}")


def check(directories):
    for directory in directories:
        version, digests = pinned(directory)
        expected = (directory / "beszel_version").read_text().strip()
        if version != expected:
            raise ValueError(f"{directory}: {FILENAME} is for Beszel {version or 'no version'}, not {expected}. "
                             f"Run ./scripts/pin-checksums.py {expected} {directory}")
        if sorted(digests) != installed_assets(directory):
            raise ValueError(f"{directory}: {FILENAME} does not list exactly the assets its Dockerfile installs")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--check", action="store_true", help="Verify the pinned files without the network")
    parser.add_argument("arguments", nargs="+", metavar="VERSION DIRECTORY...")
    args = parser.parse_args()
    version, names = ("", args.arguments) if args.check else (args.arguments[0], args.arguments[1:])
    if not names:
        parser.error("Name at least one app directory")
    try:
        directories = [Path(name) for name in names]
        check(directories) if args.check else pin(version, directories)
    except (OSError, ValueError, KeyError) as error:
        sys.exit(f"Checksums not pinned: {error}")


if __name__ == "__main__":
    main()
