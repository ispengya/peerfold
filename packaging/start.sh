#!/bin/sh
set -eu
dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
printf '\nPeerfold · 启动设置与管理\n'
exec "$dir/peerfold"
