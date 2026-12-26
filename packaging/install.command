#!/bin/sh
set -eu
dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
"$dir/install.sh" "$@" || { code=$?; printf '\n安装未完成，请查看上方提示。按回车关闭窗口…'; read -r answer; exit "$code"; }
