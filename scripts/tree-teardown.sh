#!/bin/sh
# Worktree teardown script for knopher.
#
# Removes worktree-local build and test artifacts while preserving shared Go
# and npm caches for sibling worktrees. Does not delete .notes/, local
# workspace config, or tracked source files.

set -eu

REPO_ROOT="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd -P)"
cd "$REPO_ROOT"

REMOVED=""

record_removed() {
    if [ -z "$REMOVED" ]; then
        REMOVED="$1"
    else
        REMOVED="${REMOVED} $1"
    fi
}

is_tracked() {
    git ls-files --error-unmatch -- "$1" >/dev/null 2>&1
}

remove_file_if_untracked() {
    target="$1"
    if [ -f "$target" ] || [ -L "$target" ]; then
        if ! is_tracked "$target"; then
            rm -f "$target"
            record_removed "$target"
        fi
    fi
}

remove_dir_if_real() {
    dir="$1"
    if [ -d "$dir" ] && [ ! -L "$dir" ]; then
        rm -rf "$dir"
        record_removed "$dir"
    fi
}

# 1. Remove worktree-local Go binaries, build output directory, and coverage output.
for f in knopher knp coverage.txt; do
    remove_file_if_untracked "$f"
done
remove_dir_if_real "bin"

# 2. Remove untracked Go test binaries (*.test) and profile outputs (*.out).
FOUND_FILES="$(find . \( -path './.git' -o -path './.notes' \) -prune -o -type f \( -name '*.test' -o -name '*.out' \) -print 2>/dev/null || true)"
if [ -n "$FOUND_FILES" ]; then
    OLD_IFS="$IFS"
    IFS='
'
    for raw_path in $FOUND_FILES; do
        rel_path="${raw_path#./}"
        remove_file_if_untracked "$rel_path"
    done
    IFS="$OLD_IFS"
fi

# 3. Remove any worktree-local Node dependency directories.
for d in node_modules landing/node_modules; do
    remove_dir_if_real "$d"
done

WORKTREE_COUNT="$(git worktree list --porcelain 2>/dev/null | grep -c '^worktree ' || true)"
if [ -z "$WORKTREE_COUNT" ] || [ "$WORKTREE_COUNT" = "0" ]; then
    WORKTREE_COUNT=1
fi

if [ -n "$REMOVED" ]; then
    echo "tree-teardown: cleaned ${REMOVED} (preserved shared caches, worktrees=${WORKTREE_COUNT})"
else
    echo "tree-teardown: workspace already clean (worktrees=${WORKTREE_COUNT})"
fi
