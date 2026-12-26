#!/bin/sh
if [ "$(uname -s)" != Linux ]; then
    echo 'Shell entry points are for Linux. Use the Peerfold desktop app on macOS or Windows.' >&2
    exit 3
fi
set -eu
dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
printf '\nPeerfold · 启动设置与管理\n'
exec "$dir/peerfold"
