#!/usr/bin/env bash
# Install only a verified CLI binary. Each user keeps their own config and session.
set -euo pipefail

if [[ $# != 1 || ! -f "$1" || ! -s "$1" ]]; then
    echo "用法  $0 <已核验的 LabHerd CLI 二进制文件>" >&2
    exit 2
fi
dir="${DESTDIR:-}/usr/local/bin"
mkdir -p -- "$dir"
temp=$(mktemp "$dir/.labherd.XXXXXXXX")
trap 'rm -f -- "$temp"' EXIT
install -m 0755 -- "$1" "$temp"
mv -fT -- "$temp" "$dir/labherd"
