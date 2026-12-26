#!/bin/sh
if [ "$(uname -s)" != Linux ]; then
    echo 'Shell entry points are for Linux. Use the Peerfold desktop app on macOS or Windows.' >&2
    exit 3
fi
set -u
action=$1
shift
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd) || exit 1
source_dir=$(CDPATH= cd -- "$script_dir/.." && pwd) || exit 1
manager_dir=$(mktemp -d "${TMPDIR:-/tmp}/peerfold-manage.XXXXXXXX") || exit 1
trap 'rm -f -- "$manager_dir/peerfold-manage"; rmdir -- "$manager_dir" 2>/dev/null || :' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
installed_manager="${HOME}/.local/lib/peerfold/peerfold-manage"
if [ "$action" = maintain ] && [ -x "$installed_manager" ]; then
    cp "$installed_manager" "$manager_dir/peerfold-manage" || exit 1
    "$manager_dir/peerfold-manage" maintain "$@"
    exit $?
fi
if ! command -v go >/dev/null 2>&1; then
    echo 'Go is required for source installation: https://go.dev/dl/' >&2
    echo 'Install Go, open a new terminal, and run setup again.' >&2
    exit 3
fi
cd "$source_dir" || exit 1
GOOS= GOARCH= CGO_ENABLED=0 GOFLAGS= go build -o "$manager_dir/peerfold-manage" ./tools/manage
build_exit=$?
if [ "$build_exit" -ne 0 ]; then
    echo 'Could not build the management tool. Check the Go version required by go.mod.' >&2
    exit "$build_exit"
fi
"$manager_dir/peerfold-manage" "$action" "$@" --source "$source_dir"
exit $?
