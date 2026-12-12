#!/usr/bin/env bash
set -euo pipefail

platform=$1
arch=$2
bin_dir=$(cd "${3:-bin}" && pwd)
out_dir=${4:-dist}
license_dir=$(cd "$(dirname "$0")/../../juicefs" && pwd)
mkdir -p "$out_dir"

if [[ "$platform" == windows ]]; then
    zip -jq "$out_dir/djfs-windows-$arch.zip" "$bin_dir/djfs.exe" "$license_dir/LICENSE"
else
    tar -czf "$out_dir/djfs-$platform-$arch.tar.gz" -C "$bin_dir" djfs -C "$license_dir" LICENSE
    tar -czf "$out_dir/juicefs-console-$platform-$arch.tar.gz" -C "$bin_dir" juicefs-console djfs -C "$license_dir" LICENSE
fi
