#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
cd "$root"
mkdir -p desktop/src-tauri/resources
core_version=${PEERFOLD_VERSION:-desktop-preview}
core_arch=${PEERFOLD_GOARCH:-$(go env GOHOSTARCH)}
case "$core_version" in
    ''|*[!a-zA-Z0-9._+-]*) echo 'Invalid Peerfold version' >&2; exit 1 ;;
esac
case "$core_arch" in
    arm64|amd64) ;;
    *) echo 'Unsupported Mac architecture' >&2; exit 1 ;;
esac
export MACOSX_DEPLOYMENT_TARGET=${MACOSX_DEPLOYMENT_TARGET:-13.0}
export CGO_CFLAGS="${CGO_CFLAGS:-} -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
export CGO_LDFLAGS="${CGO_LDFLAGS:-} -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
GOOS=darwin GOARCH="$core_arch" CGO_ENABLED=1 go build -trimpath -ldflags "-s -w -X main.version=$core_version" -o desktop/src-tauri/resources/peerfold ./cmd/peerfold
GOOS=darwin GOARCH="$core_arch" CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o desktop/src-tauri/resources/peerfold-manage ./tools/manage
# Sign nested executables before Tauri seals the outer application bundle.
# A temporary identity is sufficient for previews; Developer ID comes later.
# The core dlopens the separately installed macFUSE library. Keep hardened
# runtime, granting library-loading compatibility to this executable only.
codesign --force --sign "${APPLE_SIGNING_IDENTITY:--}" --options runtime --entitlements desktop/src-tauri/core-entitlements.plist desktop/src-tauri/resources/peerfold
codesign --force --sign "${APPLE_SIGNING_IDENTITY:--}" --options runtime desktop/src-tauri/resources/peerfold-manage
