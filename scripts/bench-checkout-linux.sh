#!/usr/bin/env bash
# Sparse-checkout a Linux kernel subset for lwbench benchmarks.
#
# Target: <repo root>/repos/benchmark/linux-6.12 (tag v6.12) with about 32k
# .c/.h files: drivers/{gpu,net,media,staging,clk}, include, kernel, fs, mm,
# net, lib, sound, security, crypto and block.
#
# Usage:
#   scripts/bench-checkout-linux.sh [--reset]
#
# Without --reset an existing checkout is validated against its manifest (or
# the pinned v6.12 commit) and only the manifest is rewritten.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR/.."
REPO_ROOT="$(git rev-parse --show-toplevel)"

LINUX_TAG="v6.12"
LINUX_URL="https://github.com/torvalds/linux.git"
# Full commit of the peeled v6.12 tag, used when no manifest exists yet.
EXPECTED_COMMIT="adc218676eef25575469234709c2d87185ca223a"

# Directory list fixed in this script; cone-mode sparse checkout.
SPARSE_DIRS=(
    drivers/gpu
    drivers/net
    drivers/media
    drivers/staging
    drivers/clk
    include
    kernel
    fs
    mm
    net
    lib
    sound
    security
    crypto
    block
)

BENCH_DIR="$REPO_ROOT/repos/benchmark"
TARGET="$BENCH_DIR/linux-6.12"
MANIFEST="$BENCH_DIR/linux-6.12.manifest.json"

usage() {
    cat <<'EOF'
Usage: scripts/bench-checkout-linux.sh [--reset]

Clones the Linux v6.12 kernel with a blobless, depth-1, cone-mode sparse
checkout into repos/benchmark/linux-6.12 and writes
repos/benchmark/linux-6.12.manifest.json.

Options:
  --reset   remove an existing repos/benchmark/linux-6.12 and clone again
  --help    show this help
EOF
}

RESET=0
for arg in "$@"; do
    case "$arg" in
        --reset)
            RESET=1
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "bench-checkout-linux: unknown argument: $arg" >&2
            usage >&2
            exit 2
            ;;
    esac
done

manifest_commit() {
    if [ ! -f "$MANIFEST" ]; then
        return 0
    fi
    sed -n 's/.*"commit"[[:space:]]*:[[:space:]]*"\([0-9a-f]*\)".*/\1/p' "$MANIFEST" | head -n 1
}

write_manifest() {
    local commit="$1"
    local list files c_files h_files bytes
    local tmp

    list="$(mktemp)"
    find "$TARGET" -path "$TARGET/.git" -prune -o \
        -type f \( -name '*.c' -o -name '*.h' \) -print >"$list"
    files="$(wc -l <"$list" | tr -d ' ')"
    c_files="$(grep -c '\.c$' "$list" || true)"
    h_files="$(grep -c '\.h$' "$list" || true)"
    rm -f "$list"

    bytes="$(find "$TARGET" -path "$TARGET/.git" -prune -o \
        -type f \( -name '*.c' -o -name '*.h' \) -printf '%s\n' |
        awk '{s += $1} END {printf "%d", s + 0}')"

    mkdir -p "$BENCH_DIR"
    tmp="$MANIFEST.tmp.$$"
    {
        printf '{\n'
        printf '  "source": "linux",\n'
        printf '  "tag": "%s",\n' "$LINUX_TAG"
        printf '  "commit": "%s",\n' "$commit"
        printf '  "files": %d,\n' "$files"
        printf '  "c_files": %d,\n' "$c_files"
        printf '  "h_files": %d,\n' "$h_files"
        printf '  "bytes": %s,\n' "$bytes"
        printf '  "sparse_dirs": [\n'
        local i comma
        for i in "${!SPARSE_DIRS[@]}"; do
            comma=","
            if [ "$i" -eq $((${#SPARSE_DIRS[@]} - 1)) ]; then
                comma=""
            fi
            printf '    "%s"%s\n' "${SPARSE_DIRS[$i]}" "$comma"
        done
        printf '  ]\n'
        printf '}\n'
    } >"$tmp"
    mv "$tmp" "$MANIFEST"
    echo "bench-checkout-linux: wrote $MANIFEST (files=$files c_files=$c_files h_files=$h_files bytes=$bytes commit=$commit)"
}

if [ -e "$TARGET" ]; then
    if [ "$RESET" -eq 1 ]; then
        rm -rf -- "$TARGET"
    else
        if [ ! -d "$TARGET/.git" ]; then
            echo "bench-checkout-linux: $TARGET exists but is not a git checkout; rerun with --reset" >&2
            exit 1
        fi
        actual="$(git -C "$TARGET" rev-parse HEAD 2>/dev/null || true)"
        expected="$(manifest_commit)"
        if [ -z "$expected" ]; then
            expected="$EXPECTED_COMMIT"
        fi
        if [ "$actual" != "$expected" ]; then
            echo "bench-checkout-linux: $TARGET HEAD ($actual) does not match expected ($expected); rerun with --reset" >&2
            exit 1
        fi
        write_manifest "$actual"
        exit 0
    fi
fi

mkdir -p "$BENCH_DIR"
git clone --filter=blob:none --no-checkout --depth 1 --branch "$LINUX_TAG" "$LINUX_URL" "$TARGET"
git -C "$TARGET" sparse-checkout init --cone
git -C "$TARGET" sparse-checkout set "${SPARSE_DIRS[@]}"
git -C "$TARGET" checkout

actual="$(git -C "$TARGET" rev-parse HEAD)"
write_manifest "$actual"
