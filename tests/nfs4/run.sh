#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
export PEERFOLD_E2E_NFS4=1 PEERFOLD_E2E_WORKLOADS=1
go run ./tools/test -v -count=1 -timeout=12m -run '^TestDarwin(NFS4|RealBuildWorkloads)' "$@" ./internal/mount
