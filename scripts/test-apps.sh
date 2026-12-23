#!/usr/bin/env bash
#
# Build and test every Beszel app in this repository.
#
# Everything is derived from the app directories themselves - the arch list
# from config.yaml, the base image from whether the Dockerfile uses apt-get - so
# adding a new beszel_* directory is picked up automatically with no edits here.
#
#   ./scripts/test-apps.sh                 # static checks + build + smoke test
#   ./scripts/test-apps.sh --static        # Bridge requires Go 1.26+ or Docker
#   ./scripts/test-apps.sh --supervisor    # also run the mock Supervisor test
#   ./scripts/test-apps.sh beszel_hub      # only these apps
#
# Written for bash 3.2 so it runs on stock macOS as well as CI.

set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${REPO_ROOT}" || exit 1

# ---------------------------------------------------------------------------
# Options
# ---------------------------------------------------------------------------
DO_STATIC=1
DO_BUILD=1
DO_SMOKE=1
DO_SUPERVISOR=0
KEEP_IMAGES=0
SELECTED=""

usage() {
    sed -n '2,14p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
    cat <<'EOF'

Options:
  --static        Static checks only (Bridge checks use Go or a Docker toolchain)
  --no-smoke      Build images but do not run them
  --supervisor    Additionally run the mock Supervisor integration test
  --keep          Keep the built test images instead of removing them
  -h, --help      Show this help
EOF
}

while [ $# -gt 0 ]; do
    case "$1" in
        --static)     DO_BUILD=0; DO_SMOKE=0 ;;
        --no-smoke)   DO_SMOKE=0 ;;
        --supervisor) DO_SUPERVISOR=1 ;;
        --keep)       KEEP_IMAGES=1 ;;
        -h|--help)    usage; exit 0 ;;
        -*)           echo "Unknown option: $1" >&2; usage >&2; exit 2 ;;
        *)            SELECTED="${SELECTED} ${1%/}" ;;
    esac
    shift
done

# ---------------------------------------------------------------------------
# Output helpers
# ---------------------------------------------------------------------------
if [ -t 1 ]; then
    C_RED=$'\033[31m'; C_GRN=$'\033[32m'; C_YEL=$'\033[33m'
    C_BLU=$'\033[34m'; C_DIM=$'\033[2m';  C_OFF=$'\033[0m'
else
    C_RED=""; C_GRN=""; C_YEL=""; C_BLU=""; C_DIM=""; C_OFF=""
fi

FAILURES=0
SKIPPED=0
RESULTS=""

pass()  { printf '  %sPASS%s  %s\n' "${C_GRN}" "${C_OFF}" "$*"; }
fail()  { printf '  %sFAIL%s  %s\n' "${C_RED}" "${C_OFF}" "$*"; FAILURES=$((FAILURES + 1)); }
skip()  { printf '  %sSKIP%s  %s\n' "${C_YEL}" "${C_OFF}" "$*"; SKIPPED=$((SKIPPED + 1)); }
info()  { printf '  %s%s%s\n' "${C_DIM}" "$*" "${C_OFF}"; }
head1() { printf '\n%s==> %s%s\n' "${C_BLU}" "$*" "${C_OFF}"; }

record() { RESULTS="${RESULTS}$1|$2|$3
"; }

# ---------------------------------------------------------------------------
# Discovery
# ---------------------------------------------------------------------------
APPS=""
while IFS= read -r dir; do
    [ -n "${dir}" ] || continue
    if [ -n "${SELECTED## }" ]; then
        case " ${SELECTED} " in *" ${dir} "*) ;; *) continue ;; esac
    fi
    APPS="${APPS} ${dir}"
done <<EOF
$(find . -maxdepth 2 -name config.yaml -path './beszel_*' -exec dirname {} \; | sed 's|^\./||' | sort)
EOF

if [ -z "${APPS## }" ]; then
    echo "No apps matched." >&2
    exit 2
fi

# The value of `arch:` in config.yaml, space separated.
app_arches() {
    python3 -c "
import yaml,sys
print(' '.join(yaml.safe_load(open(sys.argv[1]+'/config.yaml'))['arch']))" "$1"
}

app_version() {
    sed -nE 's/^version: "(.*)"$/\1/p' "$1/config.yaml"
}

# Debian base if the Dockerfile installs with apt-get, Alpine otherwise. Derived
# rather than configured so the two cannot drift apart.
app_base() {
    if grep -q 'apt-get' "$1/Dockerfile"; then
        echo "ghcr.io/home-assistant/base-debian:latest"
    else
        echo "ghcr.io/home-assistant/base:latest"
    fi
}

app_kind() {
    case "$1" in
        beszel_bridge) echo "bridge" ;;
        beszel_hub*) echo "hub" ;;
        *)           echo "agent" ;;
    esac
}

HOST_ARCH="$(uname -m)"
case "${HOST_ARCH}" in
    x86_64|amd64)  HOST_HA_ARCH="amd64" ;;
    arm64|aarch64) HOST_HA_ARCH="aarch64" ;;
    *)             HOST_HA_ARCH="" ;;
esac

ha_arch_to_platform() {
    case "$1" in
        amd64)   echo "linux/amd64" ;;
        aarch64) echo "linux/arm64" ;;
        *)       echo "" ;;
    esac
}

# Prefer the host architecture so the build is native; fall back to the first
# architecture the app supports (emulated, and noted as such).
app_platform() {
    _arches="$(app_arches "$1")"
    for a in ${_arches}; do
        if [ "${a}" = "${HOST_HA_ARCH}" ]; then
            ha_arch_to_platform "${a}"
            return 0
        fi
    done
    # shellcheck disable=SC2086  # deliberate word splitting
    set -- ${_arches}
    ha_arch_to_platform "$1"
}

TEST_KEY="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEVS7RCrzT7kxYP9+bcALqVpvX3apD8u7OOfwlGfYkXR test@test-apps"

# ---------------------------------------------------------------------------
# Cleanup
# ---------------------------------------------------------------------------
CREATED_CONTAINERS=""
CREATED_IMAGES=""
CREATED_NETWORK=""
TMPDIR_TEST=""
BRIDGE_OPTIONS_DIR=""

# shellcheck disable=SC2329  # invoked via the EXIT/INT/TERM trap
cleanup() {
    for c in ${CREATED_CONTAINERS}; do docker rm -f "${c}" >/dev/null 2>&1; done
    if [ "${KEEP_IMAGES}" -eq 0 ]; then
        for i in ${CREATED_IMAGES}; do docker rmi "${i}" >/dev/null 2>&1; done
    fi
    [ -n "${CREATED_NETWORK}" ] && docker network rm "${CREATED_NETWORK}" >/dev/null 2>&1
    [ -n "${TMPDIR_TEST}" ] && rm -rf "${TMPDIR_TEST}"
    [ -n "${BRIDGE_OPTIONS_DIR}" ] && rm -rf "${BRIDGE_OPTIONS_DIR}"
    return 0
}
trap cleanup EXIT
# An interrupt stops the script. Cleaning up alone would let it continue.
trap 'exit 130' INT TERM

have_docker() { docker info >/dev/null 2>&1; }

free_port() {
    _p="$1"
    while nc -z 127.0.0.1 "${_p}" >/dev/null 2>&1; do _p=$((_p + 1)); done
    echo "${_p}"
}

# ---------------------------------------------------------------------------
# Static checks
# ---------------------------------------------------------------------------
if [ "${DO_STATIC}" -eq 1 ]; then
    head1 "Static checks"

    REFERENCE_VERSION="$(grep '^version:' beszel_agent/config.yaml | sed -E 's/version: "(.*)"/\1/')"
    info "reference version (beszel_agent): ${REFERENCE_VERSION}"

    for app in ${APPS}; do
        ok=1
        kind="$(app_kind "${app}")"

        if ! python3 -c "import yaml,sys; yaml.safe_load(open(sys.argv[1]))" "${app}/config.yaml" 2>/dev/null; then
            fail "${app}: config.yaml is not valid YAML"; ok=0
        fi

        required_files="config.yaml Dockerfile run.sh DOCS.md CHANGELOG.md icon.png logo.png"
        if [ "${kind}" = "bridge" ]; then
            required_files="${required_files} compatibility.json go.mod go.sum"
        else
            required_files="${required_files} beszel_version beszel_sha256"
        fi
        for f in ${required_files}; do
            if [ ! -f "${app}/${f}" ]; then
                fail "${app}: missing ${f}"; ok=0
            fi
        done

        if ! bash -n "${app}/run.sh" 2>/dev/null; then
            fail "${app}: run.sh has a syntax error"; ok=0
        fi

        v="$(app_version "${app}")"
        if [ "${kind}" = "bridge" ]; then
            if ! [[ "${v}" =~ ^[0-9]+\.[0-9]+\.[0-9]+(\.[0-9]+)?$ ]]; then
                fail "${app}: missing or invalid independent app version ${v}"; ok=0
            fi
        elif [ "${v}" != "${REFERENCE_VERSION}" ]; then
            fail "${app}: version ${v} does not match beszel_agent ${REFERENCE_VERSION}"; ok=0
        fi

        if [ "${kind}" != "bridge" ]; then
            bv="$(tr -d '[:space:]' < "${app}/beszel_version")"
            rbv="$(tr -d '[:space:]' < beszel_agent/beszel_version)"
            if [ "${bv}" != "${rbv}" ]; then
                fail "${app}: beszel_version ${bv} does not match beszel_agent ${rbv}"; ok=0
            fi
            if ! python3 -B scripts/pin-checksums.py --check "${app}"; then
                fail "${app}: beszel_sha256 does not pin the assets of Beszel ${bv}"; ok=0
            fi
        elif ! ./scripts/test-bridge.sh; then
            fail "${app}: Go/fixture/build checks failed"; ok=0
        fi

        if grep -q '{arch}' "${app}/config.yaml"; then
            fail "${app}: config.yaml still uses the {arch} placeholder"; ok=0
        fi

        if grep -Eq '^host_pid:[[:space:]]*true' "${app}/config.yaml"; then
            fail "${app}: host_pid breaks s6-overlay (init must be PID 1)"; ok=0
        fi

        if grep -Eq '^ingress:[[:space:]]*true' "${app}/config.yaml"; then
            iport="$(sed -nE 's/^ingress_port:[[:space:]]*([0-9]+).*/\1/p' "${app}/config.yaml")"
            if [ "${kind}" = "bridge" ]; then
                grep -q '172.30.32.2' "${app}/application.go" \
                    || { fail "${app}: web interface does not restrict access to Supervisor ingress"; ok=0; }
                [ "${iport}" = "8099" ] \
                    || { fail "${app}: ingress_port differs from the Bridge listener"; ok=0; }
                [ -f "${app}/web/index.html" ] \
                    || { fail "${app}: embedded web interface is missing"; ok=0; }
            elif [ ! -f "${app}/ingress.conf" ]; then
                fail "${app}: ingress: true but there is no ingress.conf"; ok=0
            else
                grep -q '__HUB_BASE__' "${app}/ingress.conf" \
                    || { fail "${app}: ingress.conf has no __HUB_BASE__ placeholder"; ok=0; }
                # shellcheck disable=SC2013  # Placeholder matches cannot contain whitespace.
                for ph in $(grep -oE '__[A-Z][A-Z0-9_]*__' "${app}/ingress.conf" | sort -u); do
                    grep -q "${ph}" "${app}/run.sh" \
                        || { fail "${app}: run.sh never substitutes ${ph}"; ok=0; }
                done
                grep -Eq "^[[:space:]]*listen[[:space:]]+${iport}([[:space:]]|;)" "${app}/ingress.conf" \
                    || { fail "${app}: ingress.conf does not listen on ingress_port ${iport}"; ok=0; }
                grep -q '172.30.32.2' "${app}/ingress.conf" \
                    || { fail "${app}: ingress.conf does not restrict access to the Supervisor"; ok=0; }
            fi
        fi

        [ "${ok}" -eq 1 ] && pass "${app}: config, files, version, image name"
    done

    # Image names must be unique, or two apps would overwrite each other.
    dupes="$(grep -h '^image:' beszel_*/config.yaml | sort | uniq -d)"
    if [ -n "${dupes}" ]; then
        fail "duplicate image names: ${dupes}"
    else
        pass "all image names are unique"
    fi

    if command -v shellcheck >/dev/null 2>&1; then
        if shellcheck -e SC1008 beszel_*/run.sh beszel_*/healthcheck-http.sh; then
            pass "shellcheck"
        else
            fail "shellcheck reported problems"
        fi
    elif have_docker; then
        if docker run --rm -v "${REPO_ROOT}:/mnt" -w /mnt koalaman/shellcheck:stable \
                -e SC1008 beszel_*/run.sh beszel_*/healthcheck-http.sh; then
            pass "shellcheck (via docker)"
        else
            fail "shellcheck reported problems"
        fi
    else
        skip "shellcheck (not installed, Docker unavailable)"
    fi

    # The Dockerfiles carry documented `hadolint ignore=` directives for the
    # version-pinning rules, so a clean run is the expected state and any new
    # finding is a real one worth failing on.
    HADOLINT=""
    if command -v hadolint >/dev/null 2>&1; then
        HADOLINT="hadolint"
    elif have_docker; then
        HL_IMAGE="hadolint/hadolint"
        if docker image inspect "${HL_IMAGE}" >/dev/null 2>&1 ||
                docker pull "${HL_IMAGE}" >/dev/null 2>&1; then
            HADOLINT="docker run --rm -i ${HL_IMAGE}"
        fi
    fi
    if [ -n "${HADOLINT}" ]; then
        hl_out=""
        for app in ${APPS}; do
            out="$(${HADOLINT} < "${app}/Dockerfile" 2>&1)"
            [ -n "${out}" ] && hl_out="${hl_out}${app}: ${out}
"
        done
        if [ -z "${hl_out}" ]; then
            pass "hadolint"
        else
            fail "hadolint reported findings"
            printf '%s' "${hl_out}" | sed 's/^/        /'
        fi
    else
        skip "hadolint (not installed, unavailable via Docker)"
    fi
fi

# ---------------------------------------------------------------------------
# Build and smoke test
# ---------------------------------------------------------------------------
if [ "${DO_BUILD}" -eq 1 ]; then
    if ! have_docker; then
        head1 "Build"
        skip "Docker is not running - skipping build and smoke tests"
        DO_BUILD=0; DO_SMOKE=0; DO_SUPERVISOR=0
    fi
fi

if [ "${DO_BUILD}" -eq 1 ]; then
    head1 "Build images"
    for app in ${APPS}; do
        base="$(app_base "${app}")"
        platform="$(app_platform "${app}")"
        image="beszel-app-test/${app}:local"
        note=""
        case " $(app_arches "${app}") " in
            *" ${HOST_HA_ARCH} "*) ;;
            *) note=" ${C_YEL}(emulated: app does not support ${HOST_HA_ARCH})${C_OFF}" ;;
        esac

        info "${app}: ${platform} from $(basename "${base}")${note}"
        build_log="$(mktemp "${TMPDIR:-/tmp}/beszel-build-${app}.XXXXXX")" || exit 1
        if docker build --progress=plain --platform "${platform}" --build-arg "BUILD_FROM=${base}" \
                --build-arg "BUILD_VERSION=$(app_version "${app}")" \
                -t "${image}" "${app}/" >"${build_log}" 2>&1; then
            rm -f "${build_log}"
            CREATED_IMAGES="${CREATED_IMAGES} ${image}"
            size="$(docker images "${image}" --format '{{.Size}}')"
            pass "${app}: built (${size})"
            record "${app}" build ok
        else
            fail "${app}: build failed"
            # The Dockerfile excerpt at the end can hide the actual error.
            sed 's/^/        /' "${build_log}"
            info "Full build log saved to ${build_log}"
            record "${app}" build FAIL
        fi
    done
fi

if [ "${DO_SMOKE}" -eq 1 ]; then
    head1 "Smoke test"
    port="$(free_port 18090)"
    for app in ${APPS}; do
        image="beszel-app-test/${app}:local"
        docker image inspect "${image}" >/dev/null 2>&1 || { skip "${app}: no image to run"; continue; }

        platform="$(app_platform "${app}")"
        kind="$(app_kind "${app}")"
        cname="beszel-test-$$-${app}"
        CREATED_CONTAINERS="${CREATED_CONTAINERS} ${cname}"

        if [ "${kind}" = "hub" ]; then
            port="$(free_port "${port}")"
            docker run -d --name "${cname}" --platform "${platform}" \
                -p "${port}:8090" "${image}" >/dev/null 2>&1
        elif [ "${kind}" = "bridge" ]; then
            BRIDGE_OPTIONS_DIR="$(mktemp -d)"
            cat > "${BRIDGE_OPTIONS_DIR}/options.json" <<'BRIDGEJSON'
{"hub_url":"http://hub.invalid:8090","hub_email":"reader@example.com","hub_password":"test-password","mqtt_source":"manual","mqtt_host":"broker.invalid","mqtt_port":1883,"poll_interval":30,"stale_after":180,"discovery_prefix":"homeassistant","ha_status_topic":"homeassistant/status"}
BRIDGEJSON
            docker run -d --name "${cname}" --platform "${platform}" \
                -e BESZEL_BRIDGE_CONFIG=/test-options.json \
                -v "${BRIDGE_OPTIONS_DIR}/options.json:/test-options.json:ro" \
                "${image}" >/dev/null 2>&1
        else
            docker run -d --name "${cname}" --platform "${platform}" \
                -e BESZEL_KEY="${TEST_KEY}" \
                -e BESZEL_HUB_URL="http://0.0.0.0" \
                -e BESZEL_TOKEN="test-token" \
                "${image}" >/dev/null 2>&1
        fi

        ok=1
        if [ "${kind}" = "hub" ]; then
            healthy=0
            for _ in $(seq 1 30); do
                if curl -fsS "http://127.0.0.1:${port}/api/health" >/dev/null 2>&1; then
                    healthy=1; break
                fi
                sleep 1
            done
            [ "${healthy}" -eq 1 ] || { fail "${app}: /api/health never responded"; ok=0; }

            if grep -Eq '^ingress:[[:space:]]*true' "${app}/config.yaml"; then
                iport="$(sed -nE 's/^ingress_port:[[:space:]]*([0-9]+).*/\1/p' "${app}/config.yaml")"
                ihtml="$(docker exec "${cname}" curl -fsS \
                    -H "X-Ingress-Path: /api/hassio_ingress/TESTTOKEN" \
                    "http://127.0.0.1:${iport}/" 2>/dev/null || true)"
                if [ -z "${ihtml}" ]; then
                    fail "${app}: Ingress proxy on port ${iport} did not respond"; ok=0
                else
                    echo "${ihtml}" | grep -q '"BASE_PATH":"/api/hassio_ingress/TESTTOKEN/"' \
                        || { fail "${app}: Ingress did not rewrite BASE_PATH"; ok=0; }
                    echo "${ihtml}" | grep -q 'src="/api/hassio_ingress/TESTTOKEN/assets/' \
                        || { fail "${app}: Ingress did not rewrite asset paths"; ok=0; }
                fi
            fi
        elif [ "${kind}" = "bridge" ]; then
            healthy=0
            for _ in $(seq 1 15); do
                if docker exec "${cname}" /usr/local/bin/bridge health >/dev/null 2>&1; then
                    healthy=1; break
                fi
                sleep 1
            done
            [ "${healthy}" -eq 1 ] || { fail "${app}: liveness failed during Hub outage"; ok=0; }
            bridge_version="$(docker exec "${cname}" /usr/local/bin/bridge version 2>/dev/null)"
            bridge_label="$(docker image inspect "${image}" --format '{{index .Config.Labels "io.hass.version"}}')"
            expected_version="$(app_version "${app}")"
            if [ "${bridge_version}" != "${expected_version}" ] || [ "${bridge_label}" != "${expected_version}" ]; then
                fail "${app}: binary/image metadata does not match app version ${expected_version}"; ok=0
            fi
        else
            sleep 8
        fi

        logs="$(docker logs "${cname}" 2>&1)"
        status="$(docker inspect "${cname}" --format '{{.State.Status}}' 2>/dev/null)"

        if [ "${kind}" = "hub" ]; then
            echo "${logs}" | grep -q "Starting Beszel Hub" || { fail "${app}: hub did not start"; ok=0; }
        elif [ "${kind}" = "bridge" ]; then
            echo "${logs}" | grep -q "Starting Beszel Bridge" || { fail "${app}: Bridge did not start"; ok=0; }
        else
            echo "${logs}" | grep -q "Starting Beszel Agent" || { fail "${app}: agent did not start"; ok=0; }
            echo "${logs}" | grep -q "Starting Beszel Agent on port 45876" || { fail "${app}: agent never reached its listen port"; ok=0; }
        fi

        if echo "${logs}" | grep -q "cannot execute: required file not found"; then
            fail "${app}: binary will not execute (architecture or libc mismatch)"; ok=0
        fi
        [ "${status}" = "running" ] || { fail "${app}: container is ${status:-gone}, expected running"; ok=0; }

        if [ "${ok}" -eq 1 ]; then
            pass "${app}: starts and stays running"
            record "${app}" smoke ok
        else
            echo "${logs}" | tail -15 | sed 's/^/        /'
            record "${app}" smoke FAIL
        fi

        docker rm -f "${cname}" >/dev/null 2>&1
    done
fi

# ---------------------------------------------------------------------------
# Mock Supervisor integration
#
# Everything above uses the BESZEL_* environment overrides, which bypass bashio
# entirely. This phase stands up a fake Supervisor API so the apps take the
# path real users take: bashio reading options over HTTP.
# ---------------------------------------------------------------------------
if [ "${DO_SUPERVISOR}" -eq 1 ]; then
    head1 "Mock Supervisor integration"

    TMPDIR_TEST="$(mktemp -d)"
    cat > "${TMPDIR_TEST}/server.py" <<'PYEOF'
import json, os
from http.server import BaseHTTPRequestHandler, HTTPServer

AGENT = {
    "key": os.environ["TEST_KEY"],
    "hub_url": "http://hub.invalid:8090",
    "token": "mock-token-123",
    "environment_vars": [
        {"name": "LOG_LEVEL", "value": "debug"},
        {"name": "BAD NAME", "value": "must-be-skipped"},
    ],
    "custom_volumes": [{"host_path": "/etc", "container_path": "/etc"}],
}
HUB = {
    "app_url": "https://beszel.example.com",
    "ingress_user": "ingress@example.com",
    "environment_vars": [
        {"name": "SHARE_ALL_SYSTEMS", "value": "true"},
        {"name": "BAD NAME", "value": "must-be-skipped"},
    ],
}
BRIDGE = {
    "hub_url": "http://hub.invalid:8090",
    "hub_email": "reader@example.com",
    "hub_password": "mock-bridge-password",
    "mqtt_source": "supervisor",
    "poll_interval": 30,
}
INFO = {"watchdog": True, "state": "started"}

class H(BaseHTTPRequestHandler):
    def _send(self, obj):
        b = json.dumps(obj).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)
    def do_GET(self):
        if self.path == "/addons/self/options/config":
            # The Bridge has no schema, so Supervisor filters out every option.
            options = {"hub": HUB, "bridge": {}}.get(os.environ.get("MODE"), AGENT)
            self._send({"result": "ok", "data": options})
        elif self.path == "/services/mqtt":
            self._send({"result": "ok", "data": {"host": "broker.invalid", "port": 1883, "username": "bridge", "password": "mock-mqtt-password", "ssl": False}})
        elif self.path == "/addons/self/info":
            # Options saved by the previous release stay in Supervisor's store.
            stored = BRIDGE if os.environ.get("MODE") == "bridge" else {}
            self._send({"result": "ok", "data": dict(INFO, options=stored)})
        else:
            self._send({"result": "ok", "data": {}})
    def log_message(self, *a):
        pass

HTTPServer(("0.0.0.0", 80), H).serve_forever()
PYEOF
    cat > "${TMPDIR_TEST}/Dockerfile" <<'EOF'
FROM python:3-alpine
COPY server.py /server.py
CMD ["python3","/server.py"]
EOF

    if ! docker build -t "beszel-mock-supervisor:$$" "${TMPDIR_TEST}" >/dev/null 2>&1; then
        fail "could not build the mock Supervisor image"
    else
        CREATED_IMAGES="${CREATED_IMAGES} beszel-mock-supervisor:$$"
        CREATED_NETWORK="beszel-test-net-$$"
        docker network create "${CREATED_NETWORK}" >/dev/null 2>&1

        for app in ${APPS}; do
            image="beszel-app-test/${app}:local"
            docker image inspect "${image}" >/dev/null 2>&1 || { skip "${app}: no image to run"; continue; }

            kind="$(app_kind "${app}")"
            platform="$(app_platform "${app}")"
            mock="beszel-test-$$-mock-${app}"
            cname="beszel-test-$$-sv-${app}"
            CREATED_CONTAINERS="${CREATED_CONTAINERS} ${mock} ${cname}"

            docker run -d --name "${mock}" --network "${CREATED_NETWORK}" \
                --network-alias supervisor \
                -e MODE="${kind}" -e TEST_KEY="${TEST_KEY}" \
                "beszel-mock-supervisor:$$" >/dev/null 2>&1
            sleep 2

            docker run -d --name "${cname}" --platform "${platform}" \
                --network "${CREATED_NETWORK}" \
                -e SUPERVISOR_TOKEN=mock-token "${image}" >/dev/null 2>&1
            sleep 8

            logs="$(docker logs "${cname}" 2>&1)"
            status="$(docker inspect "${cname}" --format '{{.State.Status}}' 2>/dev/null)"
            ok=1

            if [ "${kind}" = "hub" ]; then
                echo "${logs}" | grep -q "App URL: https://beszel.example.com" \
                    || { fail "${app}: app_url was not read from the Supervisor API"; ok=0; }
                echo "${logs}" | grep -q "Ingress auto-login enabled for ingress@example.com" \
                    || { fail "${app}: ingress_user did not enable Ingress auto-login"; ok=0; }
                docker exec "${cname}" sh -c \
                    'grep -q "proxy_set_header X-Beszel-User \"ingress@example.com\";" /etc/nginx/http.d/ingress.conf' \
                    >/dev/null 2>&1 \
                    || { fail "${app}: nginx does not set the trusted auth header"; ok=0; }
                if ! docker exec -i "${cname}" sh -s >/dev/null 2>&1 <<'PROCENV'
for d in /proc/[0-9]*; do
    [ -r "${d}/environ" ] || continue
    case "$(tr '\0' ' ' < "${d}/cmdline" 2>/dev/null)" in
        *beszel\ serve*) ;;
        *) continue ;;
    esac
    tr '\0' '\n' < "${d}/environ" | grep -qx 'BESZEL_HUB_TRUSTED_PROXY_IPS=127.0.0.1' && exit 0
done
exit 1
PROCENV
                then
                    fail "${app}: trusted auth header is not restricted to the loopback proxy"; ok=0
                fi
            elif [ "${kind}" = "bridge" ]; then
                docker exec "${cname}" jq -e 'length == 0' /data/options.json >/dev/null 2>&1 \
                    || { fail "${app}: options.json should be empty, as Supervisor writes it without a schema"; ok=0; }
                docker exec "${cname}" jq -e \
                    '.version == 1 and .legacy_imported == true and .config.hub_url == "http://hub.invalid:8090" and .config.hub_password == "mock-bridge-password" and .config.mqtt_source == "supervisor" and .config.profile == "full"' \
                    /data/bridge-settings.json >/dev/null 2>&1 \
                    || { fail "${app}: options stored by Supervisor were not imported into managed settings"; ok=0; }
                docker exec "${cname}" /usr/local/bin/bridge health >/dev/null 2>&1 \
                    || { fail "${app}: Bridge liveness failed while its Hub was unavailable"; ok=0; }
                direct_status="$(docker exec "${cname}" curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8099/ 2>/dev/null)"
                [ "${direct_status}" = "403" ] \
                    || { fail "${app}: web interface accepted a request outside Ingress"; ok=0; }
            else
                echo "${logs}" | grep -q "Hub URL: http://hub.invalid:8090" \
                    || { fail "${app}: hub_url was not read from the Supervisor API"; ok=0; }
                echo "${logs}" | grep -q "Token configured" \
                    || { fail "${app}: token was not read from the Supervisor API"; ok=0; }
            fi

            # A malformed name must be skipped with a warning, never abort the
            # app - `export` fails on it and run.sh runs under `set -e`.
            if [ "${kind}" != "bridge" ]; then
                echo "${logs}" | grep -q "is not a valid variable name" \
                    || { fail "${app}: malformed environment_vars name was not rejected"; ok=0; }
            fi
            [ "${status}" = "running" ] \
                || { fail "${app}: container is ${status:-gone} after reading options"; ok=0; }

            if [ "${ok}" -eq 1 ]; then
                pass "${app}: reads Supervisor options and stays running"
                record "${app}" supervisor ok
            else
                echo "${logs}" | tail -15 | sed 's/^/        /'
                record "${app}" supervisor FAIL
            fi

            docker rm -f "${cname}" "${mock}" >/dev/null 2>&1
        done
    fi
fi

# ---------------------------------------------------------------------------
# Summary
# ---------------------------------------------------------------------------
head1 "Summary"
n=0
for app in ${APPS}; do n=$((n + 1)); done
printf '  %d app(s) checked\n' "${n}"
[ "${SKIPPED}" -gt 0 ] && printf '  %s%d check(s) skipped%s\n' "${C_YEL}" "${SKIPPED}" "${C_OFF}"

if [ "${FAILURES}" -eq 0 ]; then
    printf '  %sAll checks passed%s\n\n' "${C_GRN}" "${C_OFF}"
    exit 0
fi
printf '  %s%d check(s) failed%s\n\n' "${C_RED}" "${FAILURES}" "${C_OFF}"
exit 1
