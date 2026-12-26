#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
cd "$root"
mkdir -p desktop/src-tauri/resources
go build -trimpath -ldflags '-s -w -X main.version=desktop-preview' -o desktop/src-tauri/resources/peerfold ./cmd/peerfold
CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o desktop/src-tauri/resources/peerfold-manage ./tools/manage
