#!/bin/sh
# Generate a fresh local ClientHello. Nothing is sent to an external service.
set -eu
cd "$(dirname "$0")"
image=${1:-lan-steward:local}
session=${STEWARD_LOCAL_SESSION:-off}
case "$session" in
    off)
        clients='"clients":["192.0.2.20","192.0.2.21"]'
        set --
        ;;
    compare|enforce)
        clients='"clients":["192.0.2.20"],"lan_access":true,"router":"192.0.2.2"'
        set -- -e STEWARD_LOCAL_SESSION="$session" -e STEWARD_CONNECTION_ONLY=true -e STEWARD_LOCAL_WINDOW_SECONDS=5 -e STEWARD_STANDALONE=true
        ;;
    *) echo "Invalid local session mode" >&2; exit 2 ;;
esac
if [ "$session" = enforce ]; then
    set -- "$@" -e STEWARD_LOCAL_APPS_FILE=/tmp/standalone-apps.json
fi
meter=${STEWARD_METER:-packet}
case "$meter" in
    packet) ;;
    ebpf) set -- "$@" --cap-add BPF ;;
    *) echo 'STEWARD_METER must be packet or ebpf' >&2; exit 2 ;;
esac
fixture=$(python3 -B - "$session" <<'PY'
import base64
import ssl
import sys
from pathlib import Path
ctx=ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
output=ssl.MemoryBIO()
host='v11-reading-video-a.offline.example.org' if sys.argv[1]=='enforce' else 'v11-reading-video-a.video.example.org'
client=ctx.wrap_bio(ssl.MemoryBIO(),output,server_side=False,server_hostname=host)
try:client.do_handshake()
except ssl.SSLWantReadError:pass
hello=output.read()
assert hello.startswith(b'\x16\x03') and host.encode("ascii") in hello
s=Path('inspection-lab.sh').read_text().replace('@@HELLO@@',base64.b64encode(hello).decode('ascii'))
print(s)
PY
)
if [ "$session" != off ]; then
    fixture="$(cat standalone-lab.sh)
$fixture"
fi
docker run "$@" --pull never --rm --network none --user 0:0 --read-only \
    --security-opt no-new-privileges:true --cap-drop ALL --cap-add NET_ADMIN --cap-add NET_RAW \
    --cap-add SETUID --cap-add SETGID --cap-add KILL --memory 117m --pids-limit 120 \
    --sysctl net.ipv4.ip_forward=1 --sysctl net.ipv4.conf.all.send_redirects=0 \
    --sysctl net.ipv4.conf.default.send_redirects=0 --sysctl net.ipv4.conf.default.accept_local=1 \
    --sysctl net.ipv4.conf.default.rp_filter=0 --tmpfs /run:rw,nosuid,nodev,noexec,size=4m,mode=0755 \
    --tmpfs /run/console:rw,nosuid,nodev,noexec,size=1m,mode=0700,uid=10001,gid=10001 \
    --tmpfs /tmp:rw,nosuid,nodev,noexec,size=8m,mode=1777 \
    --tmpfs /app/.state:rw,nosuid,nodev,noexec,size=8m,mode=0700,uid=10001,gid=10001 \
    -e STEWARD_INSPECT=ndpi -e STEWARD_METER="$meter" -e STEWARD_CONSOLE_TRANSPORT=unix -e STEWARD_CONSOLE_PORT=8788 \
    -e 'STEWARD_GATEWAY_JSON={"interface":"qa0","address":"192.0.2.9/24","upstream":"192.0.2.3",'"$clients"',"dns":"192.0.2.3","budget":20,"hosts":{"~v[0-9]{1,4}(-[a-z0-9]{1,16}){0,3}-reading-video(cdn(on|[0-9]{1,4})?|-[ab])?.video.example.org":"NetFlix"}}' \
    --entrypoint /bin/sh -i "$image" -es <<SCRIPT
$fixture
SCRIPT
