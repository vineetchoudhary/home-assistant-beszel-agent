#!/usr/bin/env bash
#
# Bump selected app versions, optionally updating the upstream Beszel pin.
# Bulk bumps preserve a newer independent Bridge version.
#
# The two are independent. A packaging-only release - new app behaviour, same
# Beszel binary - bumps the app version and leaves beszel_version alone.
#
#   ./scripts/bump-version.sh 0.19.0.2                  # app version only
#   ./scripts/bump-version.sh 0.19.1 --beszel           # app version, upstream to match
#   ./scripts/bump-version.sh 0.19.0.2 --beszel=0.19.1  # app and upstream set separately
#   ./scripts/bump-version.sh --show                    # print current versions, change nothing
#   ./scripts/bump-version.sh 0.19.0.2 --dry-run        # show what would change, write nothing
#   ./scripts/bump-version.sh 0.21.2.1 --scope bridge   # Bridge only
#

set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${REPO_ROOT}" || exit 1

APP_VERSION=""
BESZEL_VERSION=""
VERSION_SCOPE="all"
BUMP_BESZEL=0
WRITE_CHANGELOG=1
DRY_RUN=0
SHOW_ONLY=0

usage() {
    sed -n '2,/^$/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
    cat <<'EOF'

Options:
  --beszel            Also write beszel_version and its checksums, using the app version
  --beszel=<version>  Also write beszel_version and its checksums, using this version instead
  --no-changelog      Keep CHANGELOG.md when changing an app version
  --scope <scope>     all (default), or bridge
  --show              Print the current versions and exit
  -n, --dry-run       Report what would change without writing
  -h, --help          Show this help
EOF
}

while [ $# -gt 0 ]; do
    case "$1" in
        --beszel)       BUMP_BESZEL=1 ;;
        --beszel=*)     BUMP_BESZEL=1; BESZEL_VERSION="${1#*=}" ;;
        --scope)        [ "$#" -ge 2 ] || { echo "--scope requires a value." >&2; exit 2; }
                        VERSION_SCOPE="$2"; shift ;;
        --scope=*)      VERSION_SCOPE="${1#*=}" ;;
        --no-changelog) WRITE_CHANGELOG=0 ;;
        --show)         SHOW_ONLY=1 ;;
        -n|--dry-run)   DRY_RUN=1 ;;
        -h|--help)      usage; exit 0 ;;
        -*)             echo "Unknown option: $1" >&2; usage >&2; exit 2 ;;
        *)              if [ -n "${APP_VERSION}" ]; then
                            echo "Unexpected argument: $1" >&2; usage >&2; exit 2
                        fi
                        APP_VERSION="$1" ;;
    esac
    shift
done

# ---------------------------------------------------------------------------
# Output helpers
# ---------------------------------------------------------------------------
if [ -t 1 ]; then
    C_RED=$'\033[31m'; C_GRN=$'\033[32m'
    C_BLU=$'\033[34m'; C_DIM=$'\033[2m';  C_OFF=$'\033[0m'
else
    C_RED=""; C_GRN=""; C_BLU=""; C_DIM=""; C_OFF=""
fi

pass()  { printf '  %sPASS%s  %s\n' "${C_GRN}" "${C_OFF}" "$*"; }
info()  { printf '  %s%s%s\n' "${C_DIM}" "$*" "${C_OFF}"; }
head1() { printf '\n%s==> %s%s\n' "${C_BLU}" "$*" "${C_OFF}"; }
die()   { printf '  %sERROR%s %s\n' "${C_RED}" "${C_OFF}" "$*" >&2; exit 1; }

# ---------------------------------------------------------------------------
# Discovery
# ---------------------------------------------------------------------------
case "${VERSION_SCOPE}" in
    all|bridge) ;;
    *) die "Unknown scope: ${VERSION_SCOPE}" ;;
esac
if [ "${VERSION_SCOPE}" = "bridge" ] && [ "${BUMP_BESZEL}" -eq 1 ]; then
    die "Bridge has no upstream binary; --beszel cannot be used with --scope bridge"
fi

APPS=""
while IFS= read -r dir; do
    [ -n "${dir}" ] || continue
    if [ "${VERSION_SCOPE}" = "bridge" ] && [ "${dir}" != "beszel_bridge" ]; then continue; fi
    APPS="${APPS} ${dir}"
done <<EOF
$(find . -maxdepth 2 -name config.yaml -path './beszel_*' -exec dirname {} \; | sed 's|^\./||' | sort)
EOF

[ -n "${APPS## }" ] || die "No beszel_* app directories found under ${REPO_ROOT}"

config_version() { sed -nE 's/^version: "(.*)"$/\1/p' "$1/config.yaml"; }
bundles_beszel() { [ "$1" != "beszel_bridge" ]; }
pinned_version() {
    if bundles_beszel "$1"; then tr -d '[:space:]' < "$1/beszel_version"; else printf '%s' 'API bridge'; fi
}

# owner/repo, so the generated changelog link matches the one publish.yml builds
# from ${{ github.repository }}. Falls back to the url: field in config.yaml.
repo_slug() {
    local url=""
    url="$(git config --get remote.origin.url 2>/dev/null)"
    case "${url}" in
        *github.com*) ;;
        *) url="$(sed -nE 's#^url: "https://github.com/(.*)"$#\1#p' beszel_agent/config.yaml)"
           printf '%s' "${url%.git}"; return ;;
    esac
    url="${url#*github.com}"
    url="${url#:}"; url="${url#/}"
    printf '%s' "${url%.git}"
}

# BSD and GNU sed disagree about -i, and writing through the existing file keeps
# its inode and permissions rather than inheriting mktemp's 0600.
replace_in_place() {
    local file="$1" expr="$2" tmp rc
    tmp="$(mktemp)" || return 1
    sed -E "${expr}" "${file}" > "${tmp}"; rc=$?
    [ "${rc}" -eq 0 ] && cat "${tmp}" > "${file}"; rc=$?
    rm -f "${tmp}"
    return "${rc}"
}

show_versions() {
    head1 "Current versions"
    printf '  %-24s %-12s %s\n' "APP" "VERSION" "BESZEL"
    for app in ${APPS}; do
        printf '  %-24s %-12s %s\n' "${app}" "$(config_version "${app}")" "$(pinned_version "${app}")"
    done
}

# ---------------------------------------------------------------------------
# Validate
# ---------------------------------------------------------------------------
if [ "${SHOW_ONLY}" -eq 1 ]; then
    show_versions
    exit 0
fi

[ -n "${APP_VERSION}" ] || { echo "Missing version." >&2; usage >&2; exit 2; }

# Three or four numeric components without leading zeros, as release-plan.py
# requires. The patterns live in variables so Bash 3.2 parses them as regexes.
VERSION_PART='(0|[1-9][0-9]*)'
APP_VERSION_PATTERN="^${VERSION_PART}([.]${VERSION_PART}){2,3}\$"
BESZEL_VERSION_PATTERN="^${VERSION_PART}([.]${VERSION_PART}){2}\$"
valid_version() {
    [[ "$1" =~ ${APP_VERSION_PATTERN} ]]
}

valid_version "${APP_VERSION}" || die "Not a version number: ${APP_VERSION}"

if [ "${BUMP_BESZEL}" -eq 1 ] && [ -z "${BESZEL_VERSION}" ]; then
    BESZEL_VERSION="${APP_VERSION}"
fi
if [ -n "${BESZEL_VERSION}" ]; then
    [[ "${BESZEL_VERSION}" =~ ${BESZEL_VERSION_PATTERN} ]] \
        || die "Expected a three-component upstream Beszel version: ${BESZEL_VERSION}"
fi

# Validate every selected app before changing any files.
for app in ${APPS}; do
    [ -f "${app}/config.yaml" ]    || die "${app}: no config.yaml"
    if bundles_beszel "${app}"; then
        [ -f "${app}/beszel_version" ] || die "${app}: no beszel_version"
    fi
    [ -n "$(config_version "${app}")" ] || die "${app}: config.yaml has no 'version: \"...\"' line"
done

old_bridge="$(config_version beszel_bridge)"
valid_version "${old_bridge}" || die "Bridge has an invalid app version: ${old_bridge}"
old_shared="$(config_version beszel_agent)"
valid_version "${old_shared}" || die "beszel_agent has an invalid app version: ${old_shared}"
BRIDGE_APP_VERSION="$(python3 - "${APP_VERSION}" "${old_bridge}" "${old_shared}" "${VERSION_SCOPE}" <<'PY'
import sys
requested, current, shared, scope = sys.argv[1:]
def key(version):
    parts = tuple(map(int, version.split(".")))
    return parts + (0,) * (4 - len(parts))
if scope == "bridge" and requested != current and key(requested) <= key(current):
    sys.exit("A Bridge version bump must be newer than its current version")
# Re-running with the current version stays a no-op; only going back is refused.
if scope == "all" and key(requested) < key(shared):
    sys.exit(f"Refusing to lower the Agent/Hub app version from {shared} to {requested}")
print(max((current, requested), key=key) if scope == "all" else requested)
PY
)" || exit 1
target_version() {
    if [ "$1" = "beszel_bridge" ]; then
        printf '%s' "${BRIDGE_APP_VERSION}"
    else
        printf '%s' "${APP_VERSION}"
    fi
}
RELEASE_TAG="v${APP_VERSION}"
if [ "${VERSION_SCOPE}" = "bridge" ]; then RELEASE_TAG="bridge-v${APP_VERSION}"; fi

SLUG="$(repo_slug)"
[ -n "${SLUG}" ] || die "Could not determine the owner/repo for the changelog link"

# ---------------------------------------------------------------------------
# Report
# ---------------------------------------------------------------------------
show_versions

head1 "Bumping to ${APP_VERSION}"
info "scope: ${VERSION_SCOPE}"
if [ "${VERSION_SCOPE}" = "all" ] && [ "${BRIDGE_APP_VERSION}" != "${APP_VERSION}" ]; then
    info "preserving newer Bridge version ${BRIDGE_APP_VERSION}"
fi
if [ "${BUMP_BESZEL}" -eq 1 ]; then
    info "upstream Beszel version -> ${BESZEL_VERSION}"
else
    info "upstream Beszel version left untouched (pass --beszel to move it too)"
fi
[ "${WRITE_CHANGELOG}" -eq 1 ] && info "changed app versions link to ${RELEASE_TAG}; existing notes are kept at unchanged versions"
[ "${DRY_RUN}" -eq 1 ] && info "dry run - nothing will be written"

# ---------------------------------------------------------------------------
# Write
# ---------------------------------------------------------------------------
head1 "Files"
CHANGED=0
BUNDLED=""
for app in ${APPS}; do
    if bundles_beszel "${app}"; then BUNDLED="${BUNDLED} ${app}"; fi
done
if [ "${BUMP_BESZEL}" -eq 1 ] && [ "${DRY_RUN}" -eq 0 ]; then
    # Comes first: a release that cannot be pinned must not change any file.
    # shellcheck disable=SC2086  # deliberate word splitting
    python3 -B scripts/pin-checksums.py "${BESZEL_VERSION}" ${BUNDLED} \
        || die "Beszel ${BESZEL_VERSION} could not be pinned; no file was changed"
fi
for app in ${APPS}; do
    old_app="$(config_version "${app}")"
    new_app="$(target_version "${app}")"
    old_pin="$(pinned_version "${app}")"
    changes=""

    [ "${old_app}" != "${new_app}" ] && changes="${changes} config.yaml ${old_app}->${new_app}"
    if [ "${BUMP_BESZEL}" -eq 1 ] && bundles_beszel "${app}" && [ "${old_pin}" != "${BESZEL_VERSION}" ]; then
        changes="${changes} beszel_version ${old_pin}->${BESZEL_VERSION}"
    fi

    if [ "${DRY_RUN}" -eq 1 ]; then
        if [ -n "${changes## }" ]; then
            info "${app}:${changes}"
            CHANGED=$((CHANGED + 1))
        else
            info "${app}: already up to date"
        fi
        continue
    fi

    replace_in_place "${app}/config.yaml" "s/^version: \".*\"$/version: \"${new_app}\"/" \
        || die "${app}: could not rewrite config.yaml"
    [ "$(config_version "${app}")" = "${new_app}" ] \
        || die "${app}: config.yaml still reports $(config_version "${app}")"

    if [ "${BUMP_BESZEL}" -eq 1 ] && bundles_beszel "${app}"; then
        printf '%s\n' "${BESZEL_VERSION}" > "${app}/beszel_version" \
            || die "${app}: could not write beszel_version"
    fi

    if [ "${WRITE_CHANGELOG}" -eq 1 ] && [ "${old_app}" != "${new_app}" ]; then
        # Byte-identical to the printf in publish.yml, so a CI regeneration is a
        # no-op instead of a spurious diff.
        printf '# Changelog\n\n[View GitHub release %s](https://github.com/%s/releases/tag/%s)\n' \
            "${RELEASE_TAG}" "${SLUG}" "${RELEASE_TAG}" > "${app}/CHANGELOG.md" \
            || die "${app}: could not write CHANGELOG.md"
    fi

    if [ -n "${changes## }" ]; then
        pass "${app}:${changes}"
        CHANGED=$((CHANGED + 1))
    else
        pass "${app}: already at ${new_app}"
    fi
done

# ---------------------------------------------------------------------------
# Summary
# ---------------------------------------------------------------------------
head1 "Summary"
if [ "${DRY_RUN}" -eq 1 ]; then
    info "${CHANGED} app(s) would change; nothing written"
    exit 0
fi

for app in ${APPS}; do
    [ "$(config_version "${app}")" = "$(target_version "${app}")" ] \
        || die "${app}: app version verification failed"
    if [ "${BUMP_BESZEL}" -eq 1 ] && bundles_beszel "${app}"; then
        [ "$(pinned_version "${app}")" = "${BESZEL_VERSION}" ] \
            || die "${app}: beszel_version did not settle at ${BESZEL_VERSION}"
        python3 -B scripts/pin-checksums.py --check "${app}" \
            || die "${app}: beszel_sha256 does not match Beszel ${BESZEL_VERSION}"
    fi
done
pass "selected app versions verified"

if [ "${CHANGED}" -eq 0 ]; then
    info "nothing changed; there is nothing new to commit or publish"
    exit 0
fi

printf '\n  Next: review with %sgit diff%s, then publish the selected apps:\n' "${C_DIM}" "${C_OFF}"
printf '    git commit -am "Bump version to %s"\n' "${APP_VERSION}"
if [ "${VERSION_SCOPE}" = "bridge" ]; then
    printf '    git push    # the workflow builds the branch it is started on\n'
    printf '    Build and Publish: image_type=bridge, bridge_version=%s\n\n' "${APP_VERSION}"
else
    # A tag run never pushes commits, and Home Assistant reads config.yaml from
    # the default branch, so the bump has to be there before the tag is pushed.
    printf '    git push    # the bump must be on the default branch before the tag\n'
    printf '    git tag -a v%s -m "Release v%s" && git push origin v%s\n\n' \
        "${APP_VERSION}" "${APP_VERSION}" "${APP_VERSION}"
fi
