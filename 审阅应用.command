#!/bin/sh
set -eu
cd "$(dirname "$0")"
printf '%s\n' 'LAN Steward 本地规则审阅' '请打开 http://127.0.0.1:8787/#reviews ，按 Control-C 退出。' '不接管网络。批准的域名将保存在本机。'
if [ -x ./dist/lan-steward ]; then
  exec ./dist/lan-steward review
fi
exec go run . review
