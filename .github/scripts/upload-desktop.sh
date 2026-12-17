#!/usr/bin/env bash
# Each job owns distinct assets. MyGo's -upload would read/modify/write the
# shared SHA256SUMS concurrently, so publish merges the local sums instead.
set -euo pipefail
target=$1
build=apps/desktop/build
dir="$build/$target"
files=("$dir/update-$target.json")
while read -r hash name; do
  case "$name" in
    install.sh)  [[ $target == linux-amd64 ]] || continue ;;
    install.ps1) [[ $target == windows-amd64 ]] || continue ;;
  esac
  files+=("$dir/$name")
  printf '%s  %s\n' "$hash" "$name"
done < "$build/SHA256SUMS" > "desktop-$target.sha256"

if [[ $target == darwin-universal ]]; then
  # Older single-architecture installs follow their original feed URL.
  for arch in arm64 amd64; do
    cp "$dir/update-$target.json" "$dir/update-darwin-$arch.json"
    files+=("$dir/update-darwin-$arch.json")
  done
fi
gh release upload "$GITHUB_REF_NAME" --repo "$GITHUB_REPOSITORY" --clobber "${files[@]}"
