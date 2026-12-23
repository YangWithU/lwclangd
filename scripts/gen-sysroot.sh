#!/usr/bin/env bash
# Regenerate the curated Linux/x86_64/glibc sysroot committed under
# sysroot/linux-x86_64/.
#
# What is extracted:
#   include/       glibc-owned headers from /usr/include (the package "glibc")
#                  plus Linux UAPI linux/, asm/, asm-generic/ from the
#                  "linux-api-headers" package. Third-party headers installed
#                  in /usr/include by other packages are intentionally skipped.
#   gcc-include/   GCC's builtin C headers (stddef.h, stdarg.h, stdbool.h,
#                  stdint.h wrapper, limits.h, float.h, ...) from the
#                  directory reported by `gcc -print-file-name=include`.
#   VERSIONS       exact package versions, source paths, extraction date and
#                  counts so the committed tree is traceable.
#
# Assumptions (see docs/SYSROOT_DESIGN.md):
#   * Arch Linux style hosts (CachyOS/Arch) where pacman owns /usr/include
#     files and the glibc/linux-api-headers/gcc packages are installed.
#   * The host is x86_64 with a glibc target; the script refuses anything else.
#   * No network is used. The inputs are the local package database and the
#     local headers already installed on disk.
#
# Optional environment overrides (for a relocated mirror of the same tree):
#   SYSROOT_INCLUDE_ROOT   defaults to /usr/include
#   SYSROOT_GCC_INCLUDE    defaults to `gcc -print-file-name=include`
#   SYSROOT_PACMAN         defaults to pacman
#
# The script builds into a staging directory next to the destination and
# replaces sysroot/linux-x86_64/ only after all copies and checks succeed.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$ROOT/sysroot/linux-x86_64"
INC_ROOT="${SYSROOT_INCLUDE_ROOT:-/usr/include}"
PACMAN="${SYSROOT_PACMAN:-pacman}"

if [ -z "${SYSROOT_GCC_INCLUDE:-}" ]; then
    GCC_INC="$(gcc -print-file-name=include)"
else
    GCC_INC="$SYSROOT_GCC_INCLUDE"
fi

if [ "$(uname -m)" != "x86_64" ]; then
    echo "gen-sysroot: host arch $(uname -m) is not x86_64" >&2
    exit 1
fi
if ! command -v "$PACMAN" >/dev/null 2>&1; then
    echo "gen-sysroot: pacman is required (Arch/CachyOS package ownership)" >&2
    exit 1
fi
if [ ! -d "$INC_ROOT" ] || [ ! -d "$GCC_INC" ]; then
    echo "gen-sysroot: missing source dirs: $INC_ROOT or $GCC_INC" >&2
    exit 1
fi

# Package ownership lists are relative to /usr/include; rewrite them to the
# configured include root so the script also works on a mirrored tree.
glibc_rel_paths() {
    "$PACMAN" -Ql glibc |
        awk '$2 ~ /^\/usr\/include\// {sub(/^\/usr\/include\//, "", $2); print $2}'
}

uapi_rel_paths() {
    "$PACMAN" -Ql linux-api-headers |
        awk '$2 ~ /^\/usr\/include\/(linux|asm|asm-generic)\// {sub(/^\/usr\/include\//, "", $2); print $2}'
}

mkdir -p "$ROOT/sysroot"
STAGE="$(mktemp -d "$ROOT/sysroot/.staging.XXXXXX")"
cleanup() {
    rm -rf -- "$STAGE"
}
trap cleanup EXIT

mkdir -p "$STAGE/include" "$STAGE/gcc-include"

glibc_files=0
copy_rel() {
    # copy_rel <relative path under include root> <destination subdir>
    local rel="$1" dest="$2" src
    src="$INC_ROOT/$rel"
    # Skip directory entries in the package list; package-owned regular files
    # and symlinks to regular files are dereferenced (cp -L) so the committed
    # tree contains plain files only.
    if [ ! -f "$src" ]; then
        if [ -L "$src" ] || [ -e "$src" ]; then
            echo "gen-sysroot: package entry is not a regular file: $src" >&2
            exit 1
        fi
        echo "gen-sysroot: missing package-owned file: $src" >&2
        exit 1
    fi
    mkdir -p "$STAGE/$dest/$(dirname "$rel")"
    cp -L -- "$src" "$STAGE/$dest/$rel"
    chmod 0644 "$STAGE/$dest/$rel"
}

while IFS= read -r rel; do
    [ -n "$rel" ] || continue
    case "$rel" in
        */) continue ;; # directory entry from pacman -Ql
    esac
    if [ -f "$INC_ROOT/$rel" ]; then
        copy_rel "$rel" include
        glibc_files=$((glibc_files + 1))
    elif [ -d "$INC_ROOT/$rel" ]; then
        continue
    else
        copy_rel "$rel" include # reports the missing file
    fi
done < <(glibc_rel_paths | LC_ALL=C sort)

# Go's embed.FS rejects trees containing paths that collide case-insensitively
# (Linux UAPI ships legacy iptables headers that differ only by letter case).
# Keep the canonical lowercase/real definition and skip the colliding variant;
# see docs/SYSROOT_DESIGN.md for the list and the resulting caveat.
skip_case_collision() {
    case "$1" in
        linux/netfilter_ipv4/ipt_ECN.h|linux/netfilter_ipv4/ipt_TTL.h|linux/netfilter_ipv6/ip6t_HL.h|linux/netfilter/xt_CONNMARK.h|linux/netfilter/xt_DSCP.h|linux/netfilter/xt_MARK.h|linux/netfilter/xt_RATEEST.h|linux/netfilter/xt_TCPMSS.h)
            return 0
            ;;
    esac
    return 1
}

uapi_files=0
skipped_collisions=0
while IFS= read -r rel; do
    [ -n "$rel" ] || continue
    case "$rel" in
        */) continue ;;
    esac
    if skip_case_collision "$rel"; then
        skipped_collisions=$((skipped_collisions + 1))
        continue
    fi
    if [ -f "$INC_ROOT/$rel" ]; then
        copy_rel "$rel" include
        uapi_files=$((uapi_files + 1))
    elif [ -d "$INC_ROOT/$rel" ]; then
        continue
    else
        copy_rel "$rel" include
    fi
done < <(uapi_rel_paths | LC_ALL=C sort)

gcc_files=0
while IFS= read -r rel; do
    [ -n "$rel" ] || continue
    src="$GCC_INC/$rel"
    mkdir -p "$STAGE/gcc-include/$(dirname "$rel")"
    cp -L -- "$src" "$STAGE/gcc-include/$rel"
    chmod 0644 "$STAGE/gcc-include/$rel"
    gcc_files=$((gcc_files + 1))
done < <(cd "$GCC_INC" && find -L . -type f -printf '%P\n' | LC_ALL=C sort)

# Fail early if the curated set lost a header the profile relies on.
required=(
    include/linux/if_ether.h
    include/linux/wireless.h
    include/linux/errqueue.h
    include/linux/types.h
    include/asm/types.h
    include/asm-generic/int-ll64.h
    include/sys/epoll.h
    include/arpa/inet.h
    include/netinet/in.h
    include/bits/types.h
    include/features.h
    gcc-include/stddef.h
    gcc-include/stdarg.h
    gcc-include/stdbool.h
    gcc-include/stdatomic.h
    gcc-include/limits.h
    gcc-include/stdint.h
)
for f in "${required[@]}"; do
    if [ ! -f "$STAGE/$f" ]; then
        echo "gen-sysroot: required header missing after extraction: $f" >&2
        exit 1
    fi
done

total_files=$(find "$STAGE" -type f ! -name VERSIONS | wc -l)
total_bytes=$(find "$STAGE" -type f ! -name VERSIONS -printf '%s\n' | awk '{s += $1} END {print s + 0}')

# Package database entries look like "glibc 2.44+r95+ga19add984c22-2" and
# "linux-api-headers 1:7.1-1"; keep the full line so the exact build/epoch is
# recorded. Fall back to empty strings only if a package lookup fails.
pkg_line() {
    "$PACMAN" -Q "$1" 2>/dev/null || true
}
GLIBC_PKG="$(pkg_line glibc)"
LINUX_API_PKG="$(pkg_line linux-api-headers)"
GCC_PKG="$(pkg_line gcc)"
GLIBC_RELEASE="$(getconf GNU_LIBC_VERSION 2>/dev/null || true)"
GCC_VERSION="$(gcc -dumpfullversion 2>/dev/null || gcc -dumpversion 2>/dev/null || true)"

cat >"$STAGE/VERSIONS" <<EOF
profile=linux-x86_64
target=linux-glibc-x86_64
host_arch=$(uname -m)
extracted_utc=$(date -u +%Y-%m-%d)
source_include=$INC_ROOT
source_gcc_include=$GCC_INC
glibc_package=$GLIBC_PKG
glibc_release=$GLIBC_RELEASE
linux_api_headers_package=$LINUX_API_PKG
gcc_package=$GCC_PKG
gcc_version=$GCC_VERSION
glibc_header_files=$glibc_files
uapi_header_files=$uapi_files
skipped_case_collision_headers=$skipped_collisions
gcc_header_files=$gcc_files
total_files=$total_files
total_bytes=$total_bytes
EOF
chmod 0644 "$STAGE/VERSIONS"

# Swap the staged tree into place. OUT is a fixed path under this worktree.
case "$OUT" in
    "$ROOT"/sysroot/linux-x86_64) ;;
    *)
        echo "gen-sysroot: refusing to replace unexpected path: $OUT" >&2
        exit 1
        ;;
esac
rm -rf -- "$OUT"
mv -- "$STAGE" "$OUT"
trap - EXIT

echo "gen-sysroot: wrote $OUT"
echo "gen-sysroot: glibc=$glibc_files uapi=$uapi_files gcc=$gcc_files total=$total_files files, $total_bytes bytes"
