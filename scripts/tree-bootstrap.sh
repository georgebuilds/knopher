#!/bin/sh
# Worktree bootstrap script for knopher.
#
# Verifies the Go toolchain against go.mod, ensures the shared Go build cache
# (GOCACHE) is ready across sibling worktrees, and hydrates optional landing/
# Node dependencies via hardlink/clone or a shared npm cache if a lockfile is
# present.
#
# Environment overrides:
#   KNOPHER_GOCACHE          Explicit shared Go build cache directory.
#   KNOPHER_NPM_CACHE_DIR    Shared npm cache directory if landing/ adds Node deps
#                            (default: ${XDG_CACHE_HOME:-~/.cache}/knopher/npm).
#   KNOPHER_ISOLATED_BUILD=1 Skip shared cache wiring.
#   KNOPHER_SKIP_NPM_SETUP=1 Skip optional landing/ node_modules hydration.
#   KNOPHER_REQUIRE_GO=1     Exit non-zero if go is missing or older than go.mod.

set -eu

REPO_ROOT="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd -P)"
cd "$REPO_ROOT"

# Append common Go/user install locations without shadowing version managers.
for bin_dir in "${HOME}/.local/bin" "/usr/local/go/bin" "${HOME}/go/bin"; do
    if [ -d "$bin_dir" ]; then
        case ":${PATH}:" in
            *":${bin_dir}:"*) ;;
            *) PATH="${PATH}:${bin_dir}" ;;
        esac
    fi
done
export PATH

default_gocache() {
    if [ "$(uname -s)" = "Darwin" ]; then
        printf '%s\n' "${HOME}/Library/Caches/go-build"
    else
        printf '%s\n' "${XDG_CACHE_HOME:-${HOME}/.cache}/go-build"
    fi
}

version_ge() {
    awk -v cur="$1" -v req="$2" '
        function norm(v, a, n, i) {
            sub(/^go/, "", v)
            sub(/[^0-9.].*$/, "", v)
            n = split(v, a, ".")
            for (i = 1; i <= 3; i++) {
                if (i > n || a[i] == "") a[i] = 0
                a[i] = a[i] + 0
            }
            return sprintf("%06d.%06d.%06d", a[1], a[2], a[3])
        }
        BEGIN { exit !(norm(cur) >= norm(req)) }
    '
}

sha256_file() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{ print $1 }'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{ print $1 }'
    elif command -v openssl >/dev/null 2>&1; then
        openssl dgst -sha256 "$1" | awk '{ print $NF }'
    else
        return 1
    fi
}

find_primary_worktree() {
    git worktree list --porcelain 2>/dev/null | sed -n 's/^worktree //p' | head -n 1 || true
}

hydrate_node_modules() {
    subdir="$1"
    npm_cache="$2"
    primary_root="$3"

    [ -f "${subdir}/package-lock.json" ] || return 0
    if [ -d "${subdir}/node_modules" ]; then
        return 0
    fi

    if [ -n "$primary_root" ] && [ "$primary_root" != "$REPO_ROOT" ] \
        && [ -d "${primary_root}/${subdir}/node_modules" ] \
        && [ -f "${primary_root}/${subdir}/package-lock.json" ]; then
        src_hash="$(sha256_file "${primary_root}/${subdir}/package-lock.json" || true)"
        dst_hash="$(sha256_file "${subdir}/package-lock.json" || true)"
        if [ -n "$src_hash" ] && [ "$src_hash" = "$dst_hash" ]; then
            if cp -al "${primary_root}/${subdir}/node_modules" "${subdir}/node_modules" 2>/dev/null; then
                echo "tree-bootstrap: hardlinked ${subdir}/node_modules from ${primary_root}"
                return 0
            elif cp -Rc "${primary_root}/${subdir}/node_modules" "${subdir}/node_modules" 2>/dev/null; then
                echo "tree-bootstrap: cloned ${subdir}/node_modules from ${primary_root}"
                return 0
            fi
        fi
    fi

    if command -v npm >/dev/null 2>&1; then
        mkdir -p "$npm_cache"
        npm --prefix "$subdir" ci --prefer-offline --no-audit --no-fund --cache "$npm_cache" >/dev/null
        echo "tree-bootstrap: installed ${subdir}/node_modules using shared cache ${npm_cache}"
    else
        echo "tree-bootstrap: npm not found on PATH; skipping ${subdir}/node_modules" >&2
    fi
}

REQUIRED_GO="$(awk '$1 == "go" { print $2; exit }' go.mod 2>/dev/null || true)"
HAS_GO=0

if command -v go >/dev/null 2>&1; then
    HAS_GO=1
    INSTALLED_GO="$(go version 2>/dev/null | awk '{ print $3 }' | sed 's/^go//')"
    if [ -n "$REQUIRED_GO" ] && [ -n "$INSTALLED_GO" ]; then
        if version_ge "$INSTALLED_GO" "$REQUIRED_GO"; then
            echo "tree-bootstrap: go ${INSTALLED_GO} ready (go.mod requires >= ${REQUIRED_GO})"
        else
            echo "tree-bootstrap: go ${INSTALLED_GO} is older than go.mod (${REQUIRED_GO}); upgrade Go or allow GOTOOLCHAIN auto" >&2
            if [ "${KNOPHER_REQUIRE_GO:-0}" = "1" ]; then
                exit 1
            fi
        fi
    else
        echo "tree-bootstrap: go ready ($(go version))"
    fi
else
    if [ -n "$REQUIRED_GO" ]; then
        echo "tree-bootstrap: go not found on PATH (go.mod requires >= ${REQUIRED_GO}); install Go before building" >&2
    else
        echo "tree-bootstrap: go not found on PATH; install Go before building" >&2
    fi
    if [ "${KNOPHER_REQUIRE_GO:-0}" = "1" ]; then
        exit 1
    fi
fi

if [ "${KNOPHER_ISOLATED_BUILD:-0}" = "1" ]; then
    echo "tree-bootstrap: isolated build mode (KNOPHER_ISOLATED_BUILD=1); skipping shared cache wiring"
else
    if [ -n "${KNOPHER_GOCACHE:-}" ]; then
        TARGET_GOCACHE="$KNOPHER_GOCACHE"
        mkdir -p "$TARGET_GOCACHE"
        if [ "$HAS_GO" = "1" ] && [ -z "${GOCACHE:-}" ]; then
            go env -w "GOCACHE=${TARGET_GOCACHE}" >/dev/null
        fi
        echo "tree-bootstrap: shared Go build cache ready (${TARGET_GOCACHE})"
    elif [ "$HAS_GO" = "1" ]; then
        ACTIVE_GOCACHE="$(go env GOCACHE 2>/dev/null || true)"
        if [ -n "$ACTIVE_GOCACHE" ] && [ "$ACTIVE_GOCACHE" != "off" ]; then
            mkdir -p "$ACTIVE_GOCACHE"
            echo "tree-bootstrap: shared Go build cache ready (${ACTIVE_GOCACHE})"
        else
            echo "tree-bootstrap: Go build cache is disabled (GOCACHE=${ACTIVE_GOCACHE:-unset})"
        fi
    else
        ACTIVE_GOCACHE="${GOCACHE:-$(default_gocache)}"
        if [ -n "$ACTIVE_GOCACHE" ] && [ "$ACTIVE_GOCACHE" != "off" ]; then
            mkdir -p "$ACTIVE_GOCACHE"
            echo "tree-bootstrap: shared Go build cache ready (${ACTIVE_GOCACHE})"
        fi
    fi
fi

if [ "${KNOPHER_SKIP_NPM_SETUP:-0}" != "1" ]; then
    NPM_CACHE_DIR="${KNOPHER_NPM_CACHE_DIR:-${XDG_CACHE_HOME:-${HOME}/.cache}/knopher/npm}"
    PRIMARY_ROOT="$(find_primary_worktree)"
    hydrate_node_modules "landing" "$NPM_CACHE_DIR" "$PRIMARY_ROOT"
fi
