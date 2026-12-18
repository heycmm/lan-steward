#!/bin/sh
# Test ordinary peers, managed restrictions, return traffic and loop protection.
set -eu
cd "$(dirname "$0")"
image=${1:-lan-steward:local}
docker run --pull never --rm --network none --user 0:0 --read-only \
    --security-opt no-new-privileges:true --cap-drop ALL --cap-add NET_ADMIN --cap-add NET_RAW \
    --cap-add SETUID --cap-add SETGID --cap-add KILL --memory 117m --pids-limit 120 \
    --sysctl net.ipv4.ip_forward=1 --sysctl net.ipv4.conf.all.send_redirects=0 \
    --sysctl net.ipv4.conf.default.send_redirects=0 --sysctl net.ipv4.conf.default.accept_local=1 \
    --sysctl net.ipv4.conf.default.rp_filter=0 --tmpfs /run:rw,nosuid,nodev,noexec,size=4m,mode=0755 \
    --tmpfs /run/console:rw,nosuid,nodev,noexec,size=1m,mode=0700,uid=10001,gid=10001 \
    --tmpfs /tmp:rw,nosuid,nodev,noexec,size=8m,mode=1777 \
    --tmpfs /app/.state:rw,nosuid,nodev,noexec,size=8m,mode=0700,uid=10001,gid=10001 \
    -e STEWARD_INSPECT=ndpi -e STEWARD_METER=packet -e STEWARD_CONSOLE_TRANSPORT=unix -e STEWARD_CONSOLE_PORT=8788 \
    -e 'STEWARD_GATEWAY_JSON={"interface":"qa0","address":"192.0.2.9/24","upstream":"192.0.2.3","clients":["192.0.2.20"],"lan_access":true,"router":"192.0.2.2","dns":"192.0.2.3","budget":20,"hosts":{"~v[0-9]{1,4}(-[a-z0-9]{1,16}){0,3}-reading-video(cdn(on|[0-9]{1,4})?|-[ab])?.video.example.org":"NetFlix"}}' \
    --entrypoint /bin/sh -i "$image" -es < lan-access-lab.sh
