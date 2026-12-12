#!/bin/sh
# Execute only a disposable network namespace. No host paths or host devices.
set -eu
cd "$(dirname "$0")"
image=${1:-lan-steward:local}
meter=${STEWARD_METER:-packet}
case "$meter" in
    packet) set -- ;;
    ebpf) set -- --cap-add BPF ;;
    *) echo 'STEWARD_METER must be packet or ebpf' >&2; exit 2 ;;
esac
docker run --rm --network none --user 0:0 --pull=never --cap-drop ALL \
    --cap-add NET_ADMIN --cap-add NET_RAW --cap-add SETUID --cap-add SETGID --cap-add KILL "$@" \
    --security-opt no-new-privileges --pids-limit 100 --memory 110m --workdir /app \
    --tmpfs /app/.state:rw,noexec,nosuid,nodev,uid=10001,gid=10001,mode=0700,size=8m \
    --tmpfs /run/console:rw,noexec,nosuid,nodev,uid=10001,gid=10001,mode=0700,size=1m \
    --sysctl net.ipv4.ip_forward=1 --sysctl net.ipv4.conf.all.send_redirects=0 \
    --sysctl net.ipv4.conf.default.send_redirects=0 \
    -e STEWARD_METER="$meter" -e STEWARD_CONSOLE_TRANSPORT=unix -e STEWARD_CONSOLE_PORT=8788 \
    --entrypoint /bin/sh -i "$image" -es < quota-lab.sh
