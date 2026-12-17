#!/usr/bin/env bash
# MyGo beta.13 builds both slices serially inside darwin/universal. Split
# that step only, keeping MyGo's universal update target, linker flags and
# packaging. Patch a disposable CLI copy, never the SDK linked into the app.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
go mod download github.com/egoist/mygo
cp -R "$(go list -m -f '{{.Dir}}' github.com/egoist/mygo)" "$tmp/mygo"
chmod -R u+w "$tmp/mygo"
git -C "$tmp/mygo" apply --unidiff-zero "$PWD/.github/scripts/mygo-universal.patch"
cp go.mod go.sum "$tmp/"
go mod edit -modfile="$tmp/go.mod" -replace="github.com/egoist/mygo=$tmp/mygo"
go build -modfile="$tmp/go.mod" -o "$tmp/mygo-ci" github.com/egoist/mygo/cmd/mygo
"$tmp/mygo-ci" build -platform darwin/universal "$@" apps/desktop
