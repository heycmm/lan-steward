#!/bin/sh
set -eu
cd "$(dirname "$0")"
printf '%s\n' 'LAN Steward 本地演示' '请打开 http://127.0.0.1:8787 ，按 Control-C 退出。'
if [ -x ./dist/lan-steward ]; then
  exec ./dist/lan-steward demo
fi
exec go run . demo
