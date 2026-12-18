#!/bin/sh
# Exercise one routed tunnel peer inside a single disposable network namespace.
set -eu
cd "$(dirname "$0")"
test "$#" = 1 || { echo 'Usage: sh tests/vpn.sh IMAGE' >&2; exit 2; }
hello=$(python3 -B - <<'PY'
import base64
import ssl

ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
out = ssl.MemoryBIO()
client = ctx.wrap_bio(ssl.MemoryBIO(), out, server_side=False, server_hostname="edge.netflix.com")
try:
    client.do_handshake()
except ssl.SSLWantReadError:
    pass
data = out.read()
assert data.startswith(b"\x16\x03") and b"edge.netflix.com" in data
print(base64.b64encode(data).decode("ascii"))
PY
)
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
    -e STEWARD_STANDALONE=true -e STEWARD_OBSERVE_ONLY=true -e STEWARD_CONNECTION_ONLY=true \
    -e STEWARD_LOCAL_SESSION=compare -e STEWARD_LOCAL_WINDOW_SECONDS=5 -e QA_HELLO="$hello" \
    -e 'STEWARD_GATEWAY_JSON={"interface":"qa0","address":"192.0.2.9/24","upstream":"192.0.2.3","clients":["192.168.255.3"],"routed_client":"192.168.255.3","router":"192.0.2.2","lan_access":false,"dns":"192.0.2.3","budget":20}' \
    --entrypoint /bin/sh -i "$1" -es <vpn-lab.sh
