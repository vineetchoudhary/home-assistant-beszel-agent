#!/usr/bin/env python3
"""Exercise release decisions and the actual workflow scripts without publishing."""

import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
import unittest.mock

import yaml


ROOT = Path(__file__).resolve().parent.parent
SPEC = importlib.util.spec_from_file_location("release_plan", ROOT / "scripts/release-plan.py")
RELEASE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(RELEASE)
PIN_SPEC = importlib.util.spec_from_file_location("pin_checksums", ROOT / "scripts/pin-checksums.py")
PIN = importlib.util.module_from_spec(PIN_SPEC)
PIN_SPEC.loader.exec_module(PIN)
# BaseLoader keeps `on` a key and every scalar the string GitHub reads.
PUBLISH = yaml.load((ROOT / ".github/workflows/publish.yml").read_text(), Loader=yaml.BaseLoader)
VALIDATE = yaml.load((ROOT / ".github/workflows/validate.yml").read_text(), Loader=yaml.BaseLoader)
JOB = PUBLISH["jobs"]["build"]
STEPS = {step["name"]: step for step in JOB["steps"]}
# These need the network or Docker. Their conditions are still evaluated.
NOT_RUN_LOCALLY = {"Get latest release version", "Verify Bridge compatibility before releasing",
                   "Build and smoke test images"}

# Records every call. Git and the build helper then run for real; gh and docker do not.
RECORDER = '''#!/usr/bin/env python3
import json, os, pathlib, sys
command, args = pathlib.Path(sys.argv[0]).name, sys.argv[1:]
call = {"command": command, "args": args}
if "--notes-file" in args:
    call["notes"] = pathlib.Path(args[args.index("--notes-file") + 1]).read_text()
with open(os.environ["CALLS_FILE"], "a") as output:
    output.write(json.dumps(call) + "\\n")
actual = {"git": "REAL_GIT", "build-app-image.sh": "REAL_BUILD_HELPER"}.get(command)
if actual:
    os.execv(os.environ[actual], [command] + args)
if command == "gh" and args[:2] == ["release", "view"]:
    sys.exit(0 if args[2] in os.environ.get("EXISTING_RELEASES", "").split() else 1)
'''


def plan(**overrides):
    options = dict(event="workflow_dispatch", ref="refs/heads/main", current_app="0.21.1.3",
                   current_bridge="0.21.1.3", current_beszel="0.21.1", latest_beszel="0.21.2")
    return RELEASE.plan_release(**(options | overrides))


class Expression:
    """The part of GitHub's expression syntax these workflows use."""

    TOKEN = re.compile(r"\s*(?:'(?P<string>(?:[^']|'')*)'|(?P<operator>==|!=|&&|\|\||[()])"
                       r"|(?P<name>[A-Za-z_][\w.-]*))\s*")

    def __init__(self, text, context):
        self.context, self.tokens, position = context, [], 0
        while position < len(text):
            match = self.TOKEN.match(text, position)
            if not match:
                raise ValueError("Unsupported workflow expression: " + text)
            self.tokens.append((match.lastgroup, match[match.lastgroup]))
            position = match.end()

    def value(self):
        result = self.either()
        if self.tokens:
            raise ValueError("Unsupported workflow expression")
        return result

    def take(self, *operators):
        if self.tokens and self.tokens[0][0] == "operator" and self.tokens[0][1] in operators:
            return self.tokens.pop(0)[1]
        return None

    def either(self):
        value = self.both()
        while self.take("||"):
            other = self.both()
            value = value or other
        return value

    def both(self):
        value = self.comparison()
        while self.take("&&"):
            other = self.comparison()
            value = value and other
        return value

    def comparison(self):
        value = self.operand()
        operator = self.take("==", "!=")
        if operator:
            # GitHub compares strings without regard to case.
            equal = as_text(value).lower() == as_text(self.operand()).lower()
            value = equal if operator == "==" else not equal
        return value

    def operand(self):
        if self.take("("):
            value = self.either()
            if not self.take(")"):
                raise ValueError("Unbalanced workflow expression")
            return value
        kind, token = self.tokens.pop(0)
        if kind == "string":
            return token.replace("''", "'")
        if kind != "name":
            raise ValueError("Unsupported workflow expression")
        scope, _, key = token.partition(".")
        if scope == "steps":
            # A skipped step and a misspelled output are both empty on GitHub.
            step, group, output = key.split(".", 2)
            if group != "outputs":
                raise ValueError("Unsupported step property: " + token)
            return self.context["steps"].get(step, {}).get(output, "")
        if scope == "inputs":
            return self.context["inputs"].get(key, "")
        # A new github, secrets or matrix value must be added to the fixtures on purpose.
        return self.context[scope][key]


def as_text(value):
    return str(value).lower() if isinstance(value, bool) else str(value)


def holds(condition, context):
    return bool(Expression(condition, context).value())


def interpolate(text, context):
    return re.sub(r"\$\{\{(.*?)\}\}", lambda match: as_text(Expression(match[1], context).value()), text)


def shell_command(script, step, job, workflow):
    """The command line GitHub uses for a `run:` step on Linux."""
    shell = step.get("shell")
    for scope in (job, workflow):
        shell = shell or scope.get("defaults", {}).get("run", {}).get("shell")
    if shell is None:
        return ["bash", "-e", str(script)]
    if shell == "bash":
        return ["bash", "--noprofile", "--norc", "-eo", "pipefail", str(script)]
    raise ValueError("Unsupported shell: " + shell)


ASSET = "beszel-agent_linux_amd64.tar.gz"


def checksums(version):
    """The pin file of a fixture app. Each fixture release repeats its last digit."""
    return f"# Beszel {version}\n{version[-1] * 64}  {ASSET}\n"


def fixture_app(directory, version):
    (directory / "beszel_version").write_text(version + "\n")
    (directory / "beszel_sha256").write_text(checksums(version))
    (directory / "Dockerfile").write_text(f'BESZEL_ASSET="{ASSET}"\n')


def fixture_releases(directory, *versions):
    """GitHub's release API for these versions only. Any other lookup fails."""
    directory.mkdir()
    for version in versions:
        (directory / version).write_text(json.dumps({"assets": [
            {"name": ASSET, "digest": "sha256:" + version[-1] * 64}, {"name": "other.txt", "digest": None}]}))
    return directory.as_uri() + "/"


def install(path, body):
    path.write_text(body)
    path.chmod(0o755)


class ReleasePlanTests(unittest.TestCase):
    def test_manual_skip_bridge_updates_other_apps_and_creates_a_release(self):
        result = plan(image_type="all-except-bridge")
        self.assertEqual(result["image_type"], "all-except-bridge")
        self.assertEqual(result["APP_VERSION"], "0.21.2")
        self.assertEqual(result["BESZEL_VERSION"], "0.21.2")
        self.assertEqual(result["BRIDGE_APP_VERSION"], "0.21.1.3")
        self.assertEqual(result["verify_bridge"], "false")
        self.assertEqual(result["RELEASE_TAG"], "v0.21.2")

    def test_bridge_only_new_version_keeps_the_upstream_pin(self):
        result = plan(image_type="bridge", bridge_version="0.21.1.4")
        self.assertEqual(result["APP_VERSION"], "0.21.1.4")
        self.assertEqual(result["BRIDGE_APP_VERSION"], "0.21.1.4")
        self.assertEqual(result["BESZEL_VERSION"], "0.21.1")
        self.assertEqual(result["verify_bridge"], "true")
        self.assertEqual(result["RELEASE_TAG"], "bridge-v0.21.1.4")

    def test_bridge_rebuild_uses_its_own_version(self):
        result = plan(image_type="bridge", current_bridge="0.21.1.4")
        self.assertEqual(result["APP_VERSION"], "0.21.1.4")
        self.assertEqual(result["run_steps"], "true")
        self.assertEqual(result["RELEASE_TAG"], "")

    def test_forcing_a_new_bridge_version_still_creates_its_release(self):
        self.assertEqual(plan(image_type="bridge", bridge_version="0.21.1.4", force=True)["RELEASE_TAG"],
                         "bridge-v0.21.1.4")

    def test_explicit_bridge_release_accepts_a_version_already_bumped_in_git(self):
        result = plan(image_type="bridge", current_app="0.21.2", current_beszel="0.21.2",
                      current_bridge="0.21.2.1", bridge_version="0.21.2.1")
        self.assertEqual(result["RELEASE_TAG"], "bridge-v0.21.2.1")
        self.assertEqual(result["BESZEL_VERSION"], "0.21.2")

    def test_bridge_can_catch_up_after_being_skipped(self):
        result = plan(image_type="bridge", current_app="0.21.2", current_beszel="0.21.2",
                      bridge_version="0.21.2")
        self.assertEqual(result["RELEASE_TAG"], "bridge-v0.21.2")
        self.assertEqual(result["BESZEL_VERSION"], "0.21.2")

    def test_older_upstream_release_is_never_published(self):
        for options in ({"event": "schedule"}, {"image_type": "all"}, {"image_type": "all-except-bridge"}):
            with self.subTest(options=options):
                result = plan(current_app="0.21.2.1", current_bridge="0.21.2.1", current_beszel="0.21.2",
                              latest_beszel="0.20.1", **options)
                self.assertEqual(result["APP_VERSION"], "0.21.2.1")
                self.assertEqual(result["BRIDGE_APP_VERSION"], "0.21.2.1")
                self.assertEqual(result["BESZEL_VERSION"], "0.21.2")
                self.assertEqual(result["run_steps"], "false")
                self.assertEqual(result["RELEASE_TAG"], "")

    def test_upstream_pin_must_be_a_version_before_it_reaches_workflow_steps(self):
        for options in ({"event": "push", "ref": "refs/tags/v0.21.2.1"}, {"event": "schedule"}, {"image_type": "hub"}):
            with self.subTest(options=options), self.assertRaises(ValueError):
                plan(current_beszel='0.21.2"; echo injected; "', **options)

    def test_scheduled_runs_ignore_manual_controls(self):
        result = plan(event="schedule", image_type="all-except-bridge", bridge_version="invalid", force=True)
        self.assertEqual(result["image_type"], "all")
        self.assertEqual(result["verify_bridge"], "true")
        self.assertEqual(result["BRIDGE_APP_VERSION"], "0.21.2")
        self.assertEqual(result["RELEASE_TAG"], "v0.21.2")

    def test_tag_runs_ignore_manual_controls_and_keep_the_upstream_pin(self):
        # Upstream 0.21.2 is available, yet a tag builds what its commit pins.
        result = plan(event="push", ref="refs/tags/v0.21.1.3", image_type="bridge",
                      bridge_version="invalid", force=True)
        self.assertEqual(result["type"], "tag")
        self.assertEqual(result["image_type"], "all")
        self.assertEqual(result["APP_VERSION"], "0.21.1.3")
        self.assertEqual(result["BRIDGE_APP_VERSION"], "0.21.1.3")
        self.assertEqual(result["BESZEL_VERSION"], "0.21.1")
        self.assertEqual(result["run_steps"], "true")
        self.assertEqual(result["verify_bridge"], "true")

    def test_pushed_tag_gets_a_release_without_being_created_again(self):
        result = plan(event="push", ref="refs/tags/v0.21.1.3")
        self.assertEqual(result["RELEASE_TAG"], "")
        self.assertEqual(result["PUBLISH_RELEASE_TAG"], "v0.21.1.3")
        self.assertEqual(result["RELEASE_NAME"], "Release v0.21.1.3")

    def test_other_runs_release_exactly_the_tag_they_create(self):
        cases = [({"event": "schedule"}, "v0.21.2"),
                 ({"event": "schedule", "latest_beszel": "0.21.1"}, ""),
                 ({"image_type": "all-except-bridge"}, "v0.21.2"),
                 ({"latest_beszel": "0.21.1", "force": True}, ""),
                 ({"image_type": "bridge", "bridge_version": "0.21.1.4"}, "bridge-v0.21.1.4"),
                 ({"image_type": "bridge"}, ""),
                 ({"image_type": "hub"}, "")]
        for options, tag in cases:
            with self.subTest(options=options):
                result = plan(**options)
                self.assertEqual(result["RELEASE_TAG"], tag)
                self.assertEqual(result["PUBLISH_RELEASE_TAG"], tag)

    def test_tag_must_match_the_versions_committed_at_the_tag(self):
        cases = [
            # The tagged commit was never bumped.
            ({"ref": "refs/tags/v0.21.1.5"}, r"Agent/Hub apps at 0\.21\.1\.5 .* at 0\.21\.1\.3\. "
                                             r"Run \./scripts/bump-version\.sh 0\.21\.1\.5, commit"),
            # The tag was placed on a commit that already moved on.
            ({"ref": "refs/tags/v0.21.1.2"}, r"older than the Agent/Hub version 0\.21\.1\.3"),
            ({"ref": "refs/tags/v0.21.1"}, r"older than the Agent/Hub version 0\.21\.1\.3"),
            # Another spelling of the committed version would publish unreferenced images.
            ({"ref": "refs/tags/v0.21.2.0", "current_app": "0.21.2", "current_bridge": "0.21.2"},
             r"apps at 0\.21\.2\.0 .* at 0\.21\.2\. Run"),
            # A full build would have to rewrite Bridge without committing it.
            ({"ref": "refs/tags/v0.21.2", "current_app": "0.21.2", "current_beszel": "0.21.2"},
             r"Bridge at 0\.21\.2 or newer .* at 0\.21\.1\.3\. Run \./scripts/bump-version\.sh 0\.21\.2, commit"),
        ]
        for options, message in cases:
            with self.subTest(options=options), self.assertRaisesRegex(ValueError, message):
                plan(event="push", **options)

    def test_tags_that_are_not_versions_are_rejected(self):
        for tag in ("v0.21", "vnext", "v0.21.1.3-rc1", "v0.21.01.3", "v"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                plan(event="push", ref="refs/tags/" + tag)

    def test_versions_with_leading_zeros_are_rejected(self):
        for version in ("0.21.02", "00.21.2", "0.21.2.01", "0.021.2"):
            with self.subTest(version=version), self.assertRaises(ValueError):
                RELEASE.version_key(version)
        for version, key in (("0.21.0", (0, 21, 0, 0)), ("10.20.30.40", (10, 20, 30, 40)), ("0.0.0.0", (0, 0, 0, 0))):
            self.assertEqual(RELEASE.version_key(version), key)
        cases = [dict(image_type="bridge", bridge_version="0.21.02.2"),
                 dict(event="schedule", latest_beszel="0.21.02"),
                 dict(event="schedule", current_beszel="0.21.01"),
                 dict(image_type="hub", current_app="0.21.01.3"),
                 dict(image_type="hub", current_bridge="0.21.01.3")]
        for options in cases:
            with self.subTest(options=options), self.assertRaises(ValueError):
                plan(**options)

    def test_up_to_date_full_runs_skip_unless_forced(self):
        for scope in RELEASE.FULL_SCOPES:
            with self.subTest(scope=scope):
                self.assertEqual(plan(image_type=scope, latest_beszel="0.21.1")["run_steps"], "false")
                forced = plan(image_type=scope, latest_beszel="0.21.1", force=True)
                self.assertEqual(forced["run_steps"], "true")
                self.assertEqual(forced["RELEASE_TAG"], "")

    def test_pre_bumped_shared_version_is_not_released_by_a_manual_full_run(self):
        # docs/RELEASE.md: a version already committed needs a tag push instead.
        for scope in RELEASE.FULL_SCOPES:
            with self.subTest(scope=scope):
                options = dict(image_type=scope, current_app="0.21.2.1", current_bridge="0.21.2.1",
                               current_beszel="0.21.2", latest_beszel="0.21.2")
                self.assertEqual(plan(**options)["run_steps"], "false")
                forced = plan(force=True, **options)
                self.assertEqual(forced["run_steps"], "true")
                self.assertEqual(forced["RELEASE_TAG"], "")
                self.assertEqual(forced["PUBLISH_RELEASE_TAG"], "")

    def test_full_rebuild_preserves_a_newer_bridge_version(self):
        result = plan(current_bridge="0.21.2.1", latest_beszel="0.21.1", force=True)
        self.assertEqual(result["APP_VERSION"], "0.21.1.3")
        self.assertEqual(result["BRIDGE_APP_VERSION"], "0.21.2.1")

    def test_next_upstream_release_advances_bridge(self):
        self.assertEqual(plan(current_bridge="0.21.1.4")["BRIDGE_APP_VERSION"], "0.21.2")

    def test_different_versions_across_scheduled_tagged_and_manual_runs(self):
        tree = dict(current_app="0.21.2", current_bridge="0.21.2.1", current_beszel="0.21.2")
        cases = [
            ({"event": "schedule", "latest_beszel": "0.21.2"}, "0.21.2", "0.21.2.1", "false"),
            ({"event": "schedule", "latest_beszel": "0.21.3"}, "0.21.3", "0.21.3", "true"),
            # A tag keeps the newer Bridge that its commit already carries.
            ({"event": "push", "ref": "refs/tags/v0.21.2"}, "0.21.2", "0.21.2.1", "true"),
            ({"latest_beszel": "0.21.2", "force": True}, "0.21.2", "0.21.2.1", "true"),
            ({"event": "push", "ref": "refs/tags/v0.21.2.2", "current_app": "0.21.2.2",
              "current_bridge": "0.21.2.2"}, "0.21.2.2", "0.21.2.2", "true"),
            ({"event": "push", "ref": "refs/tags/v0.21.2.2", "current_app": "0.21.2.2",
              "current_bridge": "0.21.3.1"}, "0.21.2.2", "0.21.3.1", "true"),
        ]
        for options, app, bridge, run_steps in cases:
            with self.subTest(options=options):
                result = plan(**(tree | options))
                self.assertEqual(result["APP_VERSION"], app)
                self.assertEqual(result["BRIDGE_APP_VERSION"], bridge)
                self.assertEqual(result["BESZEL_VERSION"], "0.21.3" if app == "0.21.3" else "0.21.2")
                self.assertEqual(result["run_steps"], run_steps)

    def test_forcing_an_upstream_update_still_creates_its_release(self):
        for scope in RELEASE.FULL_SCOPES:
            with self.subTest(scope=scope):
                self.assertEqual(plan(image_type=scope, force=True)["RELEASE_TAG"], "v0.21.2")

    def test_upstream_pin_update_is_not_skipped_after_an_app_version_bump(self):
        result = plan(current_app="0.21.2")
        self.assertEqual(result["BESZEL_VERSION"], "0.21.2")
        self.assertEqual(result["run_steps"], "true")
        self.assertEqual(result["RELEASE_TAG"], "v0.21.2")

    def test_other_single_app_rebuilds_keep_existing_versions(self):
        for scope in sorted(RELEASE.IMAGE_TYPES - RELEASE.FULL_SCOPES - {"bridge"}):
            with self.subTest(scope=scope):
                result = plan(image_type=scope)
                self.assertEqual(result["APP_VERSION"], "0.21.1.3")
                self.assertEqual(result["BESZEL_VERSION"], "0.21.1")
                self.assertEqual(result["verify_bridge"], "false")
                self.assertEqual(result["RELEASE_TAG"], "")

    def test_invalid_manual_options_are_rejected(self):
        cases = [dict(image_type="unknown"), dict(bridge_version="0.21.1.4"),
                 dict(image_type="bridge", bridge_version="0.20.0"),
                 dict(image_type="bridge", bridge_version="$(touch unwanted)"),
                 dict(image_type="bridge", bridge_version="0.21.2\nRELEASE_TAG=bad"),
                 dict(image_type="bridge", current_bridge="0.21.1", bridge_version="0.21.1.0"),
                 dict(ref="refs/tags/v0.21.2")]
        for options in cases:
            with self.subTest(options=options), self.assertRaises(ValueError):
                plan(**options)

    def test_command_line_writes_workflow_outputs(self):
        with tempfile.TemporaryDirectory(prefix="beszel-release-plan-") as directory:
            output = Path(directory) / "outputs"
            subprocess.run([sys.executable, "-B", str(ROOT / "scripts/release-plan.py"),
                            "--event", "workflow_dispatch", "--ref", "refs/heads/main",
                            "--image-type", "bridge", "--output", str(output)],
                           check=True, capture_output=True, text=True)
            result = dict(line.split("=", 1) for line in output.read_text().splitlines())
            self.assertEqual(result["APP_VERSION"], RELEASE.config_version("beszel_bridge"))
            self.assertEqual(result["BESZEL_VERSION"], (ROOT / "beszel_agent/beszel_version").read_text().strip())
            self.assertEqual(result["verify_bridge"], "true")
            self.assertEqual(result["RELEASE_TAG"], "")
            self.assertEqual(result["PUBLISH_RELEASE_TAG"], "")


class WorkflowConfigurationTests(unittest.TestCase):
    def test_publication_is_serialized_across_refs_and_scopes(self):
        # `queue: max` keeps every waiting run; GitHub rejects it with cancel-in-progress.
        self.assertEqual(PUBLISH["concurrency"], {
            "group": "beszel-publish", "cancel-in-progress": "false", "queue": "max",
        })
        self.assertFalse(any("concurrency" in job for job in PUBLISH["jobs"].values()))
        steps = JOB["steps"]
        self.assertEqual(steps[0]["with"]["ref"], "${{ github.ref }}")
        names = [step["name"] for step in steps]
        self.assertLess(names.index("Check release tag is available"), names.index("Update selected app versions"))
        self.assertLess(names.index("Update selected app versions"), names.index("Verify Bridge compatibility before releasing"))
        self.assertLess(names.index("Verify Bridge compatibility before releasing"), names.index("Publish images"))
        self.assertEqual(PUBLISH["on"]["push"]["tags"], ["v*"])

    def test_a_hung_run_cannot_hold_the_queue_for_hours(self):
        # Normal runs take about 20 minutes; GitHub's default limit is 360.
        self.assertTrue(60 <= int(JOB["timeout-minutes"]) <= 180, JOB.get("timeout-minutes"))

    def test_each_step_keeps_its_condition(self):
        run_steps = "steps.plan.outputs.run_steps == 'true'"
        creates_tag = "steps.plan.outputs.RELEASE_TAG != ''"
        self.assertEqual([(step["name"], step.get("if")) for step in JOB["steps"]], [
            ("Checkout repository", None),
            ("Get latest release version",
             "github.event_name == 'schedule' || (github.event_name == 'workflow_dispatch' && "
             "(inputs.image_type == 'all' || inputs.image_type == 'all-except-bridge'))"),
            ("Plan release scope and versions", None),
            ("Check release tag is available", creates_tag),
            ("Login to GitHub Container Registry", run_steps),
            ("Set up QEMU", run_steps),
            ("Set up Docker Buildx", run_steps),
            ("Prepare build helpers", run_steps),
            ("Update selected app versions", run_steps),
            ("Verify Bridge compatibility before releasing", "steps.plan.outputs.verify_bridge == 'true'"),
            ("Build and smoke test images", run_steps),
            ("Publish images", run_steps),
            ("Commit app version update", run_steps),
            ("Create Git Tag", creates_tag),
            ("Create GitHub Release", "steps.plan.outputs.PUBLISH_RELEASE_TAG != ''"),
        ])

    def test_conditions_decide_as_github_would(self):
        def runs(name, event="workflow_dispatch", image_type="", **outputs):
            return holds(STEPS[name]["if"], {"steps": {"plan": outputs}, "inputs": {"image_type": image_type},
                                             "github": {"event_name": event}})
        for name in ("Check release tag is available", "Create Git Tag"):
            self.assertTrue(runs(name, RELEASE_TAG="bridge-v0.21.2.1"))
            self.assertFalse(runs(name, RELEASE_TAG=""))
            self.assertFalse(runs(name, RELEASE_TAG="", PUBLISH_RELEASE_TAG="v0.21.2.1"))
            self.assertFalse(runs(name))
        self.assertTrue(runs("Create GitHub Release", RELEASE_TAG="", PUBLISH_RELEASE_TAG="v0.21.2.1"))
        self.assertFalse(runs("Create GitHub Release", RELEASE_TAG="v0.21.2", PUBLISH_RELEASE_TAG=""))
        self.assertFalse(runs("Create GitHub Release"))
        for name in ("Prepare build helpers", "Update selected app versions", "Publish images", "Commit app version update"):
            self.assertTrue(runs(name, run_steps="true"))
            self.assertFalse(runs(name, run_steps="false", verify_bridge="true"))
            self.assertFalse(runs(name))
        self.assertTrue(runs("Verify Bridge compatibility before releasing", run_steps="false", verify_bridge="true"))
        self.assertFalse(runs("Verify Bridge compatibility before releasing", run_steps="true", verify_bridge="false"))
        lookups = [("schedule", "", True), ("workflow_dispatch", "all", True),
                   ("workflow_dispatch", "all-except-bridge", True), ("workflow_dispatch", "bridge", False),
                   ("workflow_dispatch", "hub", False), ("push", "", False), ("push", "all", False)]
        for event, image_type, expected in lookups:
            with self.subTest(event=event, image_type=image_type):
                self.assertEqual(runs("Get latest release version", event, image_type), expected)

    def test_validation_covers_release_branches_and_every_workflow(self):
        for event in ("push", "pull_request"):
            self.assertIn(".github/workflows/**", VALIDATE["on"][event]["paths"])
        self.assertEqual(VALIDATE["on"]["push"]["paths"], VALIDATE["on"]["pull_request"]["paths"])
        self.assertEqual(VALIDATE["on"]["push"]["branches"], ["main", "dev"])
        self.assertEqual(VALIDATE["permissions"], {"contents": "read"})

    def test_every_run_checks_the_pinned_hub_and_a_full_run_every_tested_hub(self):
        job = VALIDATE["jobs"]["bridge-hubs"]
        step = next(step for step in job["steps"] if step.get("id") == "select")
        self.assertEqual(job["outputs"]["hubs"], "${{ steps.select.outputs.hubs }}")
        consumer = VALIDATE["jobs"]["bridge-integration"]
        self.assertEqual(consumer["needs"], "bridge-hubs")
        self.assertEqual(consumer["strategy"]["matrix"]["hub"], "${{ fromJSON(needs.bridge-hubs.outputs.hubs) }}")
        # Releases are gated on these suites, so no trigger may skip them.
        for name in ("bridge-hubs", "bridge-integration", "bridge-standalone", "supervisor"):
            self.assertNotIn("if", VALIDATE["jobs"][name])
        cases = [("push", "", "0.99.0", ["0.99.0"]), ("pull_request", "", "0.99.0", ["0.99.0"]),
                 ("workflow_dispatch", False, "0.99.0", ["0.99.0"]),
                 ("workflow_dispatch", True, "0.99.0", ["0.98.0", "0.99.0"]),
                 # A Hub pinned by an automatic update is not in the tested list yet.
                 ("workflow_dispatch", True, "0.99.1", ["0.98.0", "0.99.0", "0.99.1"])]
        with tempfile.TemporaryDirectory(prefix="beszel-validate-") as name:
            sandbox = Path(name)
            for directory in ("beszel_hub", "beszel_bridge"):
                (sandbox / directory).mkdir()
            (sandbox / "beszel_bridge/compatibility.json").write_text(
                json.dumps({"tested_hub_versions": ["0.98.0", "0.99.0"]}))
            script, output = sandbox / "step.sh", sandbox / "output"
            script.write_text(step["run"])
            for event, full, pinned, expected in cases:
                with self.subTest(event=event, full=full, pinned=pinned):
                    (sandbox / "beszel_hub/beszel_version").write_text(pinned + "\n")
                    output.write_text("")
                    context = {"github": {"event_name": event}, "inputs": {"full": full}}
                    environment = dict(os.environ, GITHUB_OUTPUT=str(output),
                                       FULL=interpolate(step["env"]["FULL"], context))
                    completed = subprocess.run(shell_command(script, step, job, VALIDATE), cwd=sandbox,
                                               env=environment, capture_output=True, text=True)
                    self.assertEqual(completed.returncode, 0, completed.stderr)
                    self.assertEqual(output.read_text(), "hubs=" + json.dumps(expected) + "\n")

    def test_hub_matrix_checks_the_web_interface_against_the_pinned_hub(self):
        job = VALIDATE["jobs"]["bridge-integration"]
        step = next(step for step in job["steps"] if "matrix.hub" in step.get("run", ""))
        with tempfile.TemporaryDirectory(prefix="beszel-validate-") as name:
            sandbox = Path(name)
            (sandbox / "beszel_hub").mkdir()
            (sandbox / "beszel_hub/beszel_version").write_text("0.99.1\n")
            (sandbox / "bin").mkdir()
            install(sandbox / "bin/python3", '#!/usr/bin/env bash\nprintf \'%s\\n\' "$@"\n')
            environment = {"PATH": str(sandbox / "bin") + os.pathsep + os.environ["PATH"]}
            for hub in ["0.20.0", "0.21.2", "0.99.1"]:
                with self.subTest(hub=hub):
                    script = sandbox / "step.sh"
                    script.write_text(interpolate(step["run"], {"matrix": {"hub": hub}}))
                    completed = subprocess.run(shell_command(script, step, job, VALIDATE), cwd=sandbox,
                                               env=environment, capture_output=True, text=True)
                    self.assertEqual(completed.returncode, 0, completed.stderr)
                    arguments = completed.stdout.splitlines()
                    self.assertEqual(arguments[:4], ["scripts/test-bridge-e2e.py", "--build", "--hub-version", hub])
                    self.assertEqual("--web-interface" in arguments, hub == "0.99.1")


class ReleaseWorkflowTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="beszel-release-workflow-")
        self.addCleanup(self.temporary.cleanup)
        sandbox = Path(self.temporary.name).resolve()
        self.directory = sandbox / "checkout"
        self.remote = sandbox / "origin.git"
        self.tools = sandbox / "runner-tmp"
        self.scratch = sandbox / "scratch"
        self.calls = sandbox / "calls.jsonl"
        for directory in (self.directory / "scripts", self.tools, self.scratch, sandbox / "bin", sandbox / "home"):
            directory.mkdir(parents=True)
        self.calls.write_text("")
        # A runner's environment, not the developer's. A step sees a planner
        # output only through its own `env:` block or an inline expression, and
        # `git config --global` stays inside the sandbox.
        self.env = {
            "PATH": str(sandbox / "bin") + os.pathsep + os.environ["PATH"],
            "HOME": str(sandbox / "home"), "TMPDIR": str(self.scratch),
            "GIT_CONFIG_GLOBAL": str(sandbox / "home/.gitconfig"), "GIT_CONFIG_NOSYSTEM": "1",
            "CALLS_FILE": str(self.calls), "REAL_GIT": shutil.which("git"),
            "GITHUB_REPOSITORY": "example/beszel",
        }
        self.github = {"event_name": "workflow_dispatch", "ref": "refs/heads/main", "ref_name": "main"}
        self.inputs = {"image_type": "all", "bridge_version": "", "force_rebuild": False}
        for command in ("git", "gh", "docker"):
            install(sandbox / "bin" / command, RECORDER)

        # The workflow's own step writes the app table and helpers.
        self.execute("Prepare build helpers", {})
        self.build_helper = self.tools / "actual-build-app-image.sh"
        (self.tools / "build-app-image.sh").rename(self.build_helper)
        install(self.tools / "build-app-image.sh", RECORDER)
        self.env["REAL_BUILD_HELPER"] = str(self.build_helper)
        rows = [line.split("\t") for line in (self.tools / "apps.tsv").read_text().splitlines()]
        self.apps = {row[0]: row[1] for row in rows}
        self.images = {row[0]: row[2] for row in rows}

        for app in self.apps.values():
            directory = self.directory / app
            directory.mkdir()
            (directory / "config.yaml").write_text('version: "0.21.1.3"\n')
            (directory / "CHANGELOG.md").write_text("original notes\n")
            if app != "beszel_bridge":
                fixture_app(directory, "0.21.1")
        for script in ("release-plan.py", "pin-checksums.py"):
            shutil.copyfile(ROOT / "scripts" / script, self.directory / "scripts" / script)
        # Version 0.21.1 is already pinned, so looking it up again would fail.
        self.env["BESZEL_RELEASE_API"] = fixture_releases(sandbox / "releases", "0.21.2")
        # A real checkout of branch main with a real origin, as actions/checkout leaves it.
        self.git("init", "-q")
        self.git("symbolic-ref", "HEAD", "refs/heads/main")
        self.git("add", ".")
        self.git("commit", "-q", "-m", "Fixture")
        self.git("init", "-q", "--bare", str(self.remote))
        self.git("remote", "add", "origin", str(self.remote))
        self.git("push", "-q", "-u", "origin", "main")

    def git(self, *args):
        """Arrange or inspect the fixture. The identity is not configured for the steps."""
        command = [self.env["REAL_GIT"], "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", *args]
        return subprocess.run(command, cwd=self.directory, env=self.env, check=True,
                              capture_output=True, text=True).stdout.strip()

    def origin(self, *args):
        return self.git("--git-dir", str(self.remote), *args)

    def commit_versions(self, versions):
        for app, version in versions.items():
            (self.directory / app / "config.yaml").write_text('version: "' + version + '"\n')
        self.git("commit", "-q", "-a", "-m", "Fixture versions")
        self.git("push", "-q")

    def schedule(self):
        self.github.update(event_name="schedule")
        self.inputs = {}

    def dispatch(self, image_type, bridge_version="", force_rebuild=False):
        self.inputs = {"image_type": image_type, "bridge_version": bridge_version, "force_rebuild": force_rebuild}

    def push_tag(self, tag):
        """A pushed tag: it exists on origin and the checkout is detached at it."""
        self.git("tag", tag)
        self.git("push", "-q", "origin", tag)
        self.git("checkout", "-q", "--detach")
        self.github.update(event_name="push", ref="refs/tags/" + tag, ref_name=tag)
        self.inputs = {}

    def run_step(self, step, outputs):
        """Run one step the way a runner does, with only the environment it declares."""
        context = {"steps": outputs, "inputs": self.inputs, "github": self.github,
                   "secrets": {"GITHUB_TOKEN": "not-a-real-token"}}
        script = self.scratch / "step.sh"
        script.write_text(interpolate(step["run"], context).replace("/tmp/", str(self.tools) + "/"))
        self.output = self.scratch / "github-output"
        self.output.write_text("")
        environment = self.env | {
            "GITHUB_EVENT_NAME": self.github["event_name"], "GITHUB_REF": self.github["ref"],
            "GITHUB_REF_NAME": self.github["ref_name"], "GITHUB_OUTPUT": str(self.output),
        }
        environment |= {name: interpolate(value, context) for name, value in step.get("env", {}).items()}
        return subprocess.run(shell_command(script, step, JOB, PUBLISH), cwd=self.directory,
                              env=environment, capture_output=True, text=True)

    def execute(self, name, result, expected_status=0):
        completed = self.run_step(STEPS[name], {"plan": result})
        self.assertEqual(completed.returncode, expected_status, completed.stdout + completed.stderr)
        return completed

    def run_job(self, latest=""):
        """Run the job as GitHub would: skip what `if:` excludes and stop at the first failure."""
        outputs, ran = {}, []
        for step in JOB["steps"]:
            context = {"steps": outputs, "inputs": self.inputs, "github": self.github}
            if "if" in step and not holds(step["if"], context):
                continue
            ran.append(step["name"])
            if step["name"] == "Get latest release version":
                outputs["get_version"] = {"VERSION": latest}
            elif "run" in step and step["name"] not in NOT_RUN_LOCALLY | {"Prepare build helpers"}:
                # setUp already prepared the helpers.
                completed = self.run_step(step, outputs)
                if completed.returncode:
                    return ran, completed
                if "id" in step:
                    outputs[step["id"]] = dict(line.split("=", 1) for line in self.output.read_text().splitlines())
        return ran, None

    def run_job_skipping(self, *skipped, latest=""):
        ran, failure = self.run_job(latest)
        self.assertIsNone(failure, failure and failure.stdout + failure.stderr)
        self.assertEqual([name for name in STEPS if name not in ran], list(skipped))

    def recorded(self, command):
        return [call for call in map(json.loads, self.calls.read_text().splitlines()) if call["command"] == command]

    def git_calls(self, subcommand):
        return [call["args"] for call in self.recorded("git") if call["args"][0] == subcommand]

    def published(self):
        """The tags of each pushed build, from the docker arguments the real helper produced."""
        builds = []
        for call in self.recorded("docker"):
            args = call["args"]
            self.assertEqual(args[:2], ["buildx", "build"])
            self.assertIn("--push", args)
            builds.append([args[index + 1] for index, arg in enumerate(args) if arg == "-t"])
        return builds

    def images_for(self, versions):
        """Every selected app publishes its version and `latest`; Bridge also publishes its standalone image."""
        images = []
        for scope, version in versions.items():
            for name in [self.images[scope]] + (["beszel-bridge"] if scope == "bridge" else []):
                image = "ghcr.io/vineetchoudhary/" + name
                images.append([image + ":" + version, image + ":latest"])
        return images

    def created_release(self):
        """The one release this run created, after it first looked for an existing one."""
        view, create = self.recorded("gh")
        tag, title, options = create["args"][2], create["args"][4], create["args"][7:]
        self.assertEqual(view["args"], ["release", "view", tag])
        self.assertEqual(create["args"][:7], ["release", "create", tag, "--title", title,
                                              "--notes-file", create["args"][6]])
        self.assertIn("--verify-tag", options)
        return {"tag": tag, "title": title, "options": options, "notes": create["notes"]}

    def assert_created_tag(self, tag, message):
        """Origin has this one annotated tag, on the commit the branch was pushed to."""
        self.assertEqual(self.origin("for-each-ref", "--format=%(refname) %(objecttype) %(contents:subject)", "refs/tags"),
                         "refs/tags/" + tag + " tag " + message)
        self.assertEqual(self.origin("rev-parse", tag + "^{commit}"), self.origin("rev-parse", "refs/heads/main"))

    def test_harness_gives_steps_only_what_github_gives_them(self):
        probe = {"env": {"DECLARED": "${{ steps.plan.outputs.APP_VERSION }}"},
                 "run": 'false | true\necho "${DECLARED}/${APP_VERSION}/${RELEASE_TAG}/${{ steps.plan.outputs.type }}"\n'}
        outputs = {"plan": plan(image_type="bridge", bridge_version="0.21.1.4")}
        # Without a configured shell GitHub runs `bash -e`: no nounset, no pipefail.
        completed = self.run_step(probe, outputs)
        self.assertEqual((completed.returncode, completed.stdout), (0, "0.21.1.4///manual\n"))
        # Naming bash adds pipefail, so the same step then stops at its first line.
        self.assertNotEqual(self.run_step(probe | {"shell": "bash"}, outputs).returncode, 0)

    def test_skip_bridge_preserves_its_files_and_publishes_only_six_apps(self):
        self.dispatch("all-except-bridge")
        self.run_job_skipping("Verify Bridge compatibility before releasing", latest="0.21.2")
        for scope, app in self.apps.items():
            directory = self.directory / app
            version = "0.21.1.3" if scope == "bridge" else "0.21.2"
            self.assertIn('version: "' + version + '"', (directory / "config.yaml").read_text())
        self.assertEqual((self.directory / "beszel_bridge/CHANGELOG.md").read_text(), "original notes\n")
        builds = self.recorded("build-app-image.sh")
        self.assertEqual(len(builds), 6)
        self.assertNotIn("beszel_bridge", {call["args"][1] for call in builds})
        self.assertEqual(self.published(), self.images_for({scope: "0.21.2" for scope in self.apps if scope != "bridge"}))
        self.assertFalse(any("beszel_bridge/" in arg for args in self.git_calls("add") for arg in args))
        self.assertEqual(self.git("log", "-1", "--format=%s"), "Update app 0.21.2 to Beszel 0.21.2")
        self.assertEqual(self.git("status", "--porcelain"), "")
        self.assertEqual(self.origin("rev-parse", "refs/heads/main"), self.git("rev-parse", "HEAD"))
        self.assert_created_tag("v0.21.2", "Release v0.21.2")
        release = self.created_release()
        self.assertEqual((release["tag"], release["title"]), ("v0.21.2", "Release v0.21.2"))
        self.assertIn("Bridge was excluded", release["notes"])

    def test_bridge_release_changes_and_publishes_only_bridge(self):
        self.dispatch("bridge", bridge_version="0.21.1.4")
        self.run_job_skipping("Get latest release version")
        for scope, app in self.apps.items():
            directory = self.directory / app
            version = "0.21.1.4" if scope == "bridge" else "0.21.1.3"
            self.assertIn('version: "' + version + '"', (directory / "config.yaml").read_text())
            if scope != "bridge":
                self.assertEqual((directory / "beszel_version").read_text(), "0.21.1\n")
                self.assertEqual((directory / "CHANGELOG.md").read_text(), "original notes\n")
        builds = self.recorded("build-app-image.sh")
        self.assertEqual([(call["args"][1], call["args"][2]) for call in builds], [("beszel_bridge", "0.21.1.4")] * 2)
        self.assertEqual(builds[1]["args"][0], "ghcr.io/vineetchoudhary/beszel-bridge")
        self.assertEqual(builds[1]["args"][-1], "standalone")
        self.assertEqual(self.published(), self.images_for({"bridge": "0.21.1.4"}))
        self.assertEqual([args[1:] for args in self.git_calls("add")],
                         [["beszel_bridge/config.yaml", "beszel_bridge/CHANGELOG.md"]])
        self.assertEqual(self.git("log", "-1", "--format=%s"), "Update bridge app 0.21.1.4 to Beszel 0.21.1")
        self.assertEqual(self.origin("show", "main:beszel_bridge/config.yaml"), 'version: "0.21.1.4"')
        self.assert_created_tag("bridge-v0.21.1.4", "Beszel Bridge v0.21.1.4")
        release = self.created_release()
        self.assertEqual((release["tag"], release["title"]), ("bridge-v0.21.1.4", "Beszel Bridge v0.21.1.4"))
        self.assertIn("--latest=false", release["options"])
        self.assertIn("Beszel Bridge to version 0.21.1.4", release["notes"])
        self.assertIn("pinned Hub version 0.21.1\n", release["notes"])
        self.assertEqual((self.directory / "beszel_bridge/CHANGELOG.md").read_text(),
                         "# Changelog\n\n[View GitHub release bridge-v0.21.1.4]"
                         "(https://github.com/example/beszel/releases/tag/bridge-v0.21.1.4)\n")

    def test_scheduled_update_publishes_commits_tags_and_releases_everything(self):
        self.schedule()
        before = self.git("rev-parse", "HEAD")
        self.run_job_skipping(latest="0.21.2")
        self.assertEqual(self.published(), self.images_for({scope: "0.21.2" for scope in self.apps}))
        self.assertNotEqual(self.git("rev-parse", "HEAD"), before)
        self.assertEqual(self.origin("rev-parse", "refs/heads/main"), self.git("rev-parse", "HEAD"))
        self.assertEqual(self.git("log", "-1", "--format=%s"), "Update app 0.21.2 to Beszel 0.21.2")
        # The step configures its own identity; a runner has none to fall back on.
        identity = self.git("config", "--global", "user.name") + " <" + self.git("config", "--global", "user.email") + ">"
        self.assertEqual(self.git("log", "-1", "--format=%an <%ae>"), identity)
        for app in self.apps.values():
            self.assertEqual(self.origin("show", "main:" + app + "/config.yaml"), 'version: "0.21.2"')
            self.assertIn("/releases/tag/v0.21.2)", self.origin("show", "main:" + app + "/CHANGELOG.md"))
            if app != "beszel_bridge":
                self.assertEqual(self.origin("show", "main:" + app + "/beszel_version"), "0.21.2")
                self.assertEqual(self.origin("show", "main:" + app + "/beszel_sha256") + "\n", checksums("0.21.2"))
        self.assert_created_tag("v0.21.2", "Release v0.21.2")
        release = self.created_release()
        self.assertEqual((release["tag"], release["title"], release["options"]),
                         ("v0.21.2", "Release v0.21.2", ["--verify-tag"]))

    def test_upstream_release_without_checksums_is_not_published(self):
        self.env["BESZEL_RELEASE_API"] = fixture_releases(self.scratch / "incomplete")
        (self.scratch / "incomplete/0.21.2").write_text(json.dumps({"assets": [{"name": ASSET}]}))
        self.schedule()
        refs = self.origin("for-each-ref")
        ran, failure = self.run_job(latest="0.21.2")
        self.assertEqual(ran[-1], "Update selected app versions")
        self.assertIn("release v0.21.2 has no SHA-256 for " + ASSET, failure.stderr)
        self.assertEqual(self.published(), [])
        self.assertEqual(self.origin("for-each-ref"), refs)

    def test_scheduled_check_without_an_upstream_release_stops_after_planning(self):
        self.schedule()
        refs = self.origin("for-each-ref")
        ran, failure = self.run_job(latest="0.21.1")
        self.assertIsNone(failure)
        self.assertEqual(ran, ["Checkout repository", "Get latest release version", "Plan release scope and versions"])
        self.assertEqual(self.calls.read_text(), "")
        self.assertEqual(self.origin("for-each-ref"), refs)

    def test_tag_push_publishes_the_tagged_commit_and_only_adds_its_release(self):
        self.commit_versions({"beszel_bridge": "0.21.2.1"})
        self.push_tag("v0.21.1.3")
        refs = self.origin("for-each-ref")
        self.run_job_skipping("Get latest release version", "Check release tag is available", "Create Git Tag",
                              latest="0.21.2")
        versions = {scope: "0.21.2.1" if scope == "bridge" else "0.21.1.3" for scope in self.apps}
        self.assertEqual(self.published(), self.images_for(versions))
        # Nothing is rewritten, pushed or tagged: the commit already says what was published.
        self.assertEqual(self.git("status", "--porcelain"), "")
        self.assertEqual(self.git_calls("push") + self.git_calls("tag"), [])
        self.assertEqual(self.origin("for-each-ref"), refs)
        release = self.created_release()
        self.assertEqual((release["tag"], release["title"], release["options"]),
                         ("v0.21.1.3", "Release v0.21.1.3", ["--verify-tag"]))
        self.assertEqual(release["notes"],
                         "## Changes\n- Updated Beszel Agent and Hub apps to version 0.21.1.3\n"
                         "- Published Beszel Bridge version 0.21.2.1\n\n"
                         "- Upstream release notes: https://github.com/henrygd/beszel/releases/tag/v0.21.1\n")

    def test_tag_push_keeps_a_release_made_in_the_github_ui(self):
        self.push_tag("v0.21.1.3")
        self.env["EXISTING_RELEASES"] = "v0.21.1.3"
        self.run_job_skipping("Get latest release version", "Check release tag is available", "Create Git Tag")
        self.assertEqual(self.published(), self.images_for({scope: "0.21.1.3" for scope in self.apps}))
        self.assertEqual([call["args"] for call in self.recorded("gh")], [["release", "view", "v0.21.1.3"]])

    def test_tag_push_on_a_commit_without_the_version_fails_before_building(self):
        self.push_tag("v0.21.1.5")
        ran, failure = self.run_job()
        self.assertEqual(ran, ["Checkout repository", "Plan release scope and versions"])
        self.assertEqual(failure.returncode, 2)
        self.assertIn("Run ./scripts/bump-version.sh 0.21.1.5, commit and push it", failure.stderr)
        self.assertEqual(self.output.read_text(), "")
        self.assertEqual(self.calls.read_text(), "")

    def test_bridge_rebuild_commits_without_a_tag_or_release(self):
        self.dispatch("bridge")
        refs = self.origin("for-each-ref")
        self.run_job_skipping("Get latest release version", "Check release tag is available", "Create Git Tag",
                              "Create GitHub Release")
        self.assertEqual(self.published(), self.images_for({"bridge": "0.21.1.3"}))
        self.assertEqual(self.git_calls("push"), [["push"]])
        self.assertEqual(self.origin("for-each-ref"), refs)
        self.assertEqual(self.recorded("gh"), [])

    def test_forced_rebuild_of_current_versions_creates_no_tag_or_release(self):
        self.dispatch("all-except-bridge", force_rebuild=True)
        refs = self.origin("for-each-ref")
        self.run_job_skipping("Check release tag is available", "Verify Bridge compatibility before releasing",
                              "Create Git Tag", "Create GitHub Release", latest="0.21.1")
        self.assertEqual(self.published(),
                         self.images_for({scope: "0.21.1.3" for scope in self.apps if scope != "bridge"}))
        self.assertEqual(self.origin("for-each-ref"), refs)
        self.assertEqual(self.recorded("gh"), [])

    def test_full_rebuild_publishes_the_newer_bridge_at_its_own_version(self):
        directory = self.directory / "beszel_bridge"
        (directory / "config.yaml").write_text('version: "0.21.2.1"\n')
        result = plan(current_bridge="0.21.2.1", force=True)
        self.execute("Update selected app versions", result)
        self.execute("Publish images", result)
        builds = self.recorded("build-app-image.sh")
        self.assertEqual(len(builds), 8)
        for call in builds:
            expected = "0.21.2.1" if call["args"][1] == "beszel_bridge" else "0.21.2"
            self.assertEqual(call["args"][2], expected)
        self.assertEqual((directory / "CHANGELOG.md").read_text(), "original notes\n")
        for app in self.apps.values():
            if app != "beszel_bridge":
                self.assertEqual((self.directory / app / "beszel_version").read_text(), "0.21.2\n")

    def test_standalone_build_target_has_its_own_image_and_no_supervisor_labels(self):
        def build(*options):
            return subprocess.run([str(self.build_helper), "example/bridge", "beszel_bridge", "0.21.1.4", *options],
                                  cwd=self.directory, env=self.env, capture_output=True, text=True)
        for target in ("app", "standalone"):
            result = build("linux/amd64,linux/arm64", "alpine", "true", "push", target)
            self.assertEqual(result.returncode, 0, result.stderr)
            args = self.recorded("docker")[-1]["args"]
            self.assertIn("example/bridge:0.21.1.4", args)
            self.assertIn("example/bridge:latest", args)
            self.assertIn("linux/amd64,linux/arm64", args)
            self.assertIn("--push", args)
            self.assertEqual("--target" in args, target == "standalone")
            self.assertEqual("io.hass.type=app" in args, target == "app")
            self.assertEqual("io.hass.version=0.21.1.4" in args, target == "app")
        result = build("linux/amd64,linux/arm64", "alpine", "true", "load", "standalone")
        self.assertNotEqual(result.returncode, 0, "multi-platform load was accepted")

    def test_only_published_builds_move_latest(self):
        for options in (("linux/amd64", "alpine", "false", "load"), ("linux/amd64", "alpine")):
            with self.subTest(options=options):
                result = subprocess.run([str(self.build_helper), "example/agent", "beszel_agent", "0.21.2", *options],
                                        cwd=self.directory, env=self.env, capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                args = self.recorded("docker")[-1]["args"]
                self.assertIn("example/agent:0.21.2", args)
                self.assertNotIn("example/agent:latest", args)
        self.calls.write_text("")
        self.execute("Publish images", plan(image_type="hub"))
        self.assertEqual(self.published(), self.images_for({"hub": "0.21.1.3"}))

    def test_release_notes_describe_the_selected_apps(self):
        for scope in ("all", "all-except-bridge"):
            with self.subTest(scope=scope):
                self.calls.write_text("")
                self.execute("Create GitHub Release", plan(image_type=scope))
                release = self.created_release()
                self.assertEqual(release["tag"], "v0.21.2")
                self.assertEqual(release["options"], ["--verify-tag"])
                self.assertIn("Agent and Hub apps to version 0.21.2", release["notes"])
                self.assertEqual("Published Beszel Bridge" in release["notes"], scope == "all")
                self.assertEqual("Bridge was excluded" in release["notes"], scope == "all-except-bridge")

    def test_rebuilding_bridge_preserves_its_changelog(self):
        self.execute("Update selected app versions", plan(image_type="bridge"))
        self.assertEqual((self.directory / "beszel_bridge/CHANGELOG.md").read_text(), "original notes\n")

    def test_full_release_notes_report_both_app_versions(self):
        self.execute("Create GitHub Release", plan(current_bridge="0.21.2.1"))
        release = self.created_release()
        self.assertIn("Agent and Hub apps to version 0.21.2", release["notes"])
        self.assertIn("Published Beszel Bridge version 0.21.2.1", release["notes"])
        self.assertIn("releases/tag/v0.21.2", release["notes"])

    def test_pre_bumped_bridge_release_preserves_notes_and_other_apps(self):
        directory = self.directory / "beszel_bridge"
        (directory / "config.yaml").write_text('version: "0.21.2.1"\n')
        result = plan(image_type="bridge", current_bridge="0.21.2.1", bridge_version="0.21.2.1")
        self.execute("Check release tag is available", result)
        self.execute("Update selected app versions", result)
        self.execute("Publish images", result)
        self.execute("Create GitHub Release", result)
        builds = self.recorded("build-app-image.sh")
        self.assertEqual([(call["args"][1], call["args"][2]) for call in builds],
                         [("beszel_bridge", "0.21.2.1")] * 2)
        self.assertEqual((directory / "CHANGELOG.md").read_text(), "original notes\n")
        self.assertEqual(self.created_release()["tag"], "bridge-v0.21.2.1")
        for app in self.apps.values():
            if app != "beszel_bridge":
                self.assertEqual((self.directory / app / "config.yaml").read_text(), 'version: "0.21.1.3"\n')
                self.assertEqual((self.directory / app / "beszel_version").read_text(), "0.21.1\n")

    def test_existing_release_tag_is_rejected_before_publication(self):
        self.git("tag", "bridge-v0.21.1.4")
        self.git("push", "-q", "origin", "bridge-v0.21.1.4")
        self.dispatch("bridge", bridge_version="0.21.1.4")
        ran, failure = self.run_job()
        self.assertEqual(ran[-1], "Check release tag is available")
        self.assertEqual(failure.returncode, 1)
        self.assertIn("Release tag bridge-v0.21.1.4 already exists", failure.stdout)
        self.assertEqual([call["command"] for call in map(json.loads, self.calls.read_text().splitlines())], ["git"])
        self.assertEqual(self.git("status", "--porcelain"), "")

    def test_release_tag_lookup_errors_are_not_treated_as_an_available_tag(self):
        self.git("remote", "set-url", "origin", str(self.remote) + "-unreachable")
        self.execute("Check release tag is available",
                     plan(image_type="bridge", bridge_version="0.21.1.4"), expected_status=128)

    def test_each_agent_and_hub_rebuild_leaves_bridge_untouched(self):
        self.commit_versions({"beszel_bridge": "0.21.2.1"})
        directory = self.directory / "beszel_bridge"
        refs = self.origin("for-each-ref")
        for scope in sorted(RELEASE.IMAGE_TYPES - RELEASE.FULL_SCOPES - {"bridge"}):
            with self.subTest(scope=scope):
                self.calls.write_text("")
                self.dispatch(scope)
                self.run_job_skipping("Get latest release version", "Check release tag is available",
                                      "Verify Bridge compatibility before releasing", "Create Git Tag",
                                      "Create GitHub Release")
                builds = self.recorded("build-app-image.sh")
                self.assertEqual([(call["args"][1], call["args"][2]) for call in builds],
                                 [(self.apps[scope], "0.21.1.3")])
                self.assertEqual(self.published(), self.images_for({scope: "0.21.1.3"}))
                self.assertEqual((directory / "config.yaml").read_text(), 'version: "0.21.2.1"\n')
                self.assertEqual((directory / "CHANGELOG.md").read_text(), "original notes\n")
                self.assertFalse(any("beszel_bridge/" in arg for args in self.git_calls("add") for arg in args))
                self.assertEqual(self.origin("for-each-ref"), refs)


class BumpVersionTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="beszel-version-bump-")
        self.addCleanup(self.temporary.cleanup)
        self.directory = Path(self.temporary.name)
        (self.directory / "scripts").mkdir()
        self.script = self.directory / "scripts/bump-version.sh"
        shutil.copyfile(ROOT / "scripts/bump-version.sh", self.script)
        shutil.copyfile(ROOT / "scripts/pin-checksums.py", self.directory / "scripts/pin-checksums.py")
        self.env = dict(os.environ, BESZEL_RELEASE_API=fixture_releases(self.directory / "releases", "0.21.3"))
        self.apps = [path.parent.name for path in ROOT.glob("beszel_*/config.yaml")]
        for app in self.apps:
            directory = self.directory / app
            directory.mkdir()
            version = "0.21.2.1" if app == "beszel_bridge" else "0.21.2"
            (directory / "config.yaml").write_text('version: "' + version + '"\nurl: "https://github.com/example/beszel"\n')
            (directory / "CHANGELOG.md").write_text("existing notes\n")
            if app != "beszel_bridge":
                fixture_app(directory, "0.21.2")

    def snapshot(self, apps=None):
        return {str(path.relative_to(self.directory)): path.read_bytes()
                for app in (self.apps if apps is None else apps)
                for path in (self.directory / app).iterdir()}

    def bump(self, *args, expected_status=0):
        result = subprocess.run(["bash", str(self.script), *args], cwd=self.directory, env=self.env,
                                capture_output=True, text=True)
        self.assertEqual(result.returncode, expected_status, result.stdout + result.stderr)
        return result

    def next_steps(self, result):
        """The commands printed after `Next:`, without their explanations."""
        lines = [line.strip() for line in result.stdout.splitlines()]
        start = next((index for index, line in enumerate(lines) if line.startswith("Next:")), None)
        if start is None:
            return None
        return [line.split("#")[0].strip() for line in lines[start + 1:] if line]

    def test_bulk_bump_preserves_a_newer_bridge_and_existing_notes(self):
        before = self.snapshot()
        result = self.bump("0.21.2")
        self.assertEqual(self.snapshot(), before)
        # Nothing changed, so there is nothing to commit, push or tag.
        self.assertIsNone(self.next_steps(result))
        for instruction in ("git commit", "git push", "git tag"):
            self.assertNotIn(instruction, result.stdout)

    def test_bridge_scope_updates_only_bridge_with_its_release_link(self):
        others = [app for app in self.apps if app != "beszel_bridge"]
        before = self.snapshot(others)
        result = self.bump("0.21.2.2", "--scope", "bridge")
        self.assertEqual(self.snapshot(others), before)
        self.assertIn('version: "0.21.2.2"', (self.directory / "beszel_bridge/config.yaml").read_text())
        self.assertIn("/bridge-v0.21.2.2", (self.directory / "beszel_bridge/CHANGELOG.md").read_text())
        self.assertFalse((self.directory / "beszel_bridge/beszel_version").exists())
        # The dispatched workflow builds what is on the branch, so the commit is pushed first.
        self.assertEqual(self.next_steps(result), [
            'git commit -am "Bump version to 0.21.2.2"', "git push",
            "Build and Publish: image_type=bridge, bridge_version=0.21.2.2"])

    def test_next_upstream_bump_advances_bridge_too(self):
        result = self.bump("0.21.3", "--beszel")
        for app in self.apps:
            self.assertIn('version: "0.21.3"', (self.directory / app / "config.yaml").read_text())
            self.assertIn("/v0.21.3", (self.directory / app / "CHANGELOG.md").read_text())
            if app != "beszel_bridge":
                self.assertEqual((self.directory / app / "beszel_sha256").read_text(), checksums("0.21.3"))
        # A tag run never pushes commits, so the bump reaches the branch before the tag.
        self.assertEqual(self.next_steps(result), [
            'git commit -am "Bump version to 0.21.3"', "git push",
            'git tag -a v0.21.3 -m "Release v0.21.3" && git push origin v0.21.3'])
        self.assertRegex(result.stdout, r"git push +# .*default branch")

    def test_unavailable_upstream_release_changes_no_files(self):
        before = self.snapshot()
        result = self.bump("0.21.4", "--beszel", expected_status=1)
        self.assertIn("Beszel 0.21.4 could not be pinned; no file was changed", result.stderr)
        self.assertEqual(self.snapshot(), before)

    def test_no_changelog_keeps_release_notes_while_bumping(self):
        self.bump("0.21.2.2", "--no-changelog")
        for app in self.apps:
            self.assertIn('version: "0.21.2.2"', (self.directory / app / "config.yaml").read_text())
            self.assertEqual((self.directory / app / "CHANGELOG.md").read_text(), "existing notes\n")

    def test_dry_run_preserves_all_files(self):
        before = self.snapshot()
        result = self.bump("0.21.3", "--dry-run")
        self.assertEqual(self.snapshot(), before)
        self.assertIn(str(len(self.apps)) + " app(s) would change; nothing written", result.stdout)
        self.assertIsNone(self.next_steps(result))

    def test_lower_shared_version_is_refused(self):
        for version in ("0.21.1", "0.21.1.9", "0.20.9"):
            with self.subTest(version=version):
                before = self.snapshot()
                result = self.bump(version, expected_status=1)
                self.assertIn("Refusing to lower the Agent/Hub app version from 0.21.2 to " + version, result.stderr)
                self.assertEqual(self.snapshot(), before)

    def test_invalid_scope_or_version_combinations_do_not_mutate_files(self):
        for args in (("0.21.2", "--scope=bridge"),
                     ("0.21.3", "--scope=bridge", "--beszel"),
                     ("0.21.2.1", "--beszel"),
                     ("0.21",), ("0.21.2.1.5",), ("0.21.3", "--scope=invalid"),
                     ("0.21.03",), ("00.21.3",), ("0.21.3.01",), ("0.21.2.02", "--scope=bridge"),
                     ("0.21.3", "--beszel=0.21.03"), ("0.21.3", "--dry-run", "--beszel=0.021.3")):
            with self.subTest(args=args):
                before = self.snapshot()
                self.bump(*args, expected_status=1)
                self.assertEqual(self.snapshot(), before)


class ChecksumTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="beszel-checksums-")
        self.addCleanup(self.temporary.cleanup)
        self.directory = Path(self.temporary.name)
        self.apps = [self.directory / name for name in ("beszel_agent", "beszel_hub")]
        for app in self.apps:
            app.mkdir()
            (app / "config.yaml").write_text("arch:\n  - aarch64\n  - amd64\nports:\n  8090/tcp: 8090\n")
            fixture_app(app, "0.21.2")

    def pin(self, version, *arguments, api="", **environment):
        return subprocess.run([sys.executable, "-B", str(ROOT / "scripts/pin-checksums.py"), version, *arguments,
                               *map(str, self.apps)], capture_output=True, text=True,
                              env=dict(os.environ, BESZEL_RELEASE_API=api or "file:///unavailable/", **environment))

    def test_repository_pins_exactly_what_its_dockerfiles_install(self):
        apps = sorted(path.parent for path in ROOT.glob("beszel_*/beszel_version"))
        self.assertEqual(len(apps), 6)
        PIN.check(apps)
        for app in apps:
            dockerfile = (app / "Dockerfile").read_text()
            verified, unpacked = dockerfile.index("sha256sum -c"), dockerfile.index("tar -xzf")
            self.assertLess(dockerfile.index("DOWNLOAD_URL="), verified, app.name)
            self.assertLess(verified, unpacked, app.name)

    def test_assets_follow_the_dockerfile_and_architectures(self):
        dockerfile = self.apps[0] / "Dockerfile"
        dockerfile.write_text('x="beszel-agent_linux_${BESZEL_ARCH}.tar.gz"\n')
        self.assertEqual(PIN.installed_assets(self.apps[0]), [
            "beszel-agent_linux_amd64.tar.gz", "beszel-agent_linux_arm64.tar.gz"])
        self.assertIn("does not list exactly the assets", self.pin("--check").stderr)
        dockerfile.write_text("FROM scratch\n")
        self.assertIn("found no Beszel release asset", self.pin("--check").stderr)

    def test_unchanged_version_needs_no_network(self):
        self.assertEqual(self.pin("0.21.2").returncode, 0)
        self.assertEqual(self.pin("--check").returncode, 0)

    def test_check_names_the_command_for_a_stale_pin(self):
        (self.apps[1] / "beszel_version").write_text("0.21.3\n")
        result = self.pin("--check")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("is for Beszel 0.21.2, not 0.21.3. Run ./scripts/pin-checksums.py 0.21.3", result.stderr)

    def test_a_failure_leaves_every_app_unchanged(self):
        api = fixture_releases(self.directory / "releases", "0.21.3")
        # The Hub needs an asset that this release does not have.
        (self.apps[1] / "Dockerfile").write_text('x="beszel_linux_amd64.tar.gz"\n')
        before = {path: path.read_bytes() for app in self.apps for path in app.iterdir()}
        for version, message in (("0.21.3", "has no SHA-256 for beszel_linux_amd64.tar.gz"),
                                 ("0.21.4", "cannot read Beszel release v0.21.4"), ("latest", "not a Beszel version")):
            with self.subTest(version=version):
                result = self.pin(version, api=api)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(message, result.stderr)
                self.assertEqual({path: path.read_bytes() for app in self.apps for path in app.iterdir()}, before)

    def test_first_pin_creates_the_file_and_a_malformed_one_is_reported(self):
        api = fixture_releases(self.directory / "releases", "0.21.3")
        (self.apps[0] / "beszel_sha256").unlink()
        self.assertEqual(self.pin("0.21.3", api=api).returncode, 0)
        for app in self.apps:
            self.assertEqual((app / "beszel_sha256").read_text(), checksums("0.21.3"))
        (self.apps[0] / "beszel_sha256").write_text("# Beszel 0.21.3\nnot-a-digest  file\n")
        self.assertIn("is malformed", self.pin("--check").stderr)

    def test_workflow_token_is_sent_only_to_github(self):
        requests = []

        class Response:
            __enter__ = lambda self: self
            __exit__ = lambda self, *_: None
            read = lambda self, *_: b'{"assets": []}'

        for api, sent in ((PIN.RELEASE_API, "Bearer private"), ("https://mirror.example/v", None)):
            with unittest.mock.patch.object(PIN, "urlopen", side_effect=lambda request, timeout: requests.append(request) or Response()), \
                    unittest.mock.patch.object(PIN, "RELEASE_API", api), \
                    unittest.mock.patch.dict(os.environ, {"GITHUB_TOKEN": "private"}):
                PIN.release_digests("0.21.2")
            self.assertEqual(requests[-1].get_header("Authorization"), sent)
        self.assertTrue(PIN.RELEASE_API.startswith("https://api.github.com/repos/henrygd/beszel/"))


if __name__ == "__main__":
    unittest.main()
