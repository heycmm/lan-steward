#!/bin/sh
set -eu
# Execute only inside the disposable namespace launched by inspection.sh.
test "$(id -u)" = 0
test -x /usr/local/bin/entrypoint
test "$(ip -o link show | wc -l)" = 1
test -z "$(ip -4 -o route show default)"
test "$STEWARD_INSPECT" = ndpi
session_mode=${STEWARD_LOCAL_SESSION:-off}
test_app=NetFlix
if [ "$session_mode" = enforce ];then
    test_app='本地短剧示例'
    printf '%s\n' '[{"name":"本地短剧示例","category":"休闲娱乐","subcategory":"视频软件","hosts":["v11-reading-video-a.offline.example.org","edge.example.org"]}]' >"$STEWARD_LOCAL_APPS_FILE"
    chmod 0444 "$STEWARD_LOCAL_APPS_FILE"
fi
trap 'code=$?; if test "$code" != 0; then echo "Diagnostic state"; tail -20 /tmp/entry.log; nft -n list table ip lan_steward; ss -n -4 -t; ip -4 rule; fi' EXIT
: > /tmp/entry.log
ip link add links type bridge
ip link set links up
ip link add near type vrf table 1041
ip link add far type vrf table 1042
ip link set near up
ip link set far up
for side in qa0 phone0 upstream0; do
    ip link add "$side" type veth peer name "p$side"
    ip link set "p$side" master links
    ip link set "p$side" up
    ip link set "$side" up
done
ip link set phone0 master near
ip link set upstream0 master far
ip addr add 192.0.2.9/24 dev qa0
ip neigh replace 192.0.2.3 lladdr "$(cat /sys/class/net/upstream0/address)" nud permanent dev qa0
ip route add default via 192.0.2.2 dev qa0
nft -f - <<'ZONE'
add table ip qa_lab
add chain ip qa_lab inzone { type filter hook prerouting priority raw; }
add rule ip qa_lab inzone iifname "qa0" ct zone set 42
add rule ip qa_lab inzone iifname "upstream0" ct zone set 43
add chain ip qa_lab outzone { type filter hook output priority raw; }
add rule ip qa_lab outzone tcp sport 443 ct zone set 43
ZONE
# Isolated VRFs must consult their own tables before the fixture's local table.
ip rule add pref 2000 lookup local
ip rule del pref 0
if [ "$session_mode" != off ]; then
    ip rule add pref 0 iif qa0 to 192.0.2.9/32 lookup local
    nft -f - <<'DNS_ZONE'
add rule ip qa_lab outzone udp sport 53 ct zone set 43
add rule ip qa_lab outzone ip saddr 192.0.2.9 udp sport 1053 ct zone set 42
add rule ip qa_lab outzone ip saddr 192.0.2.9 ip daddr 192.0.2.3 udp dport 53 ct zone set 42
DNS_ZONE
fi
/usr/local/bin/entrypoint gateway </dev/null > /tmp/entry.log 2>&1 &
pid=$!
for i in $(seq 1 110); do
    kill -0 "$pid"
    if [ -f /run/gateway-ready ] && [ -s /run/lan-meter-ready ] &&
       ! nft list table ip lan_steward_guard >/dev/null 2>&1; then break; fi
    sleep .2
done
/usr/local/bin/entrypoint health
ip addr add 192.0.2.20/24 dev phone0
ip addr add 192.0.2.21/24 dev phone0
ip addr add 192.0.2.3/24 dev upstream0
ip addr add 198.51.100.85/32 dev upstream0
for ip in 20 21; do ip neigh replace "192.0.2.$ip" lladdr "$(cat /sys/class/net/phone0/address)" nud permanent dev qa0; done
for dev in phone0 upstream0; do ip neigh replace 192.0.2.9 lladdr "$(cat /sys/class/net/qa0/address)" nud permanent dev "$dev"; done
ip route add default via 192.0.2.9 dev phone0 table 1041
ip route get 198.51.100.85 from 192.0.2.20 vrf near | grep 'via 192.0.2.9'
ip route get 198.51.100.85 from 192.0.2.20 iif qa0 mark 0x4c530101 | grep 'via 192.0.2.3'
socat TCP4-LISTEN:443,bind=198.51.100.85,so-bindtodevice=far,reuseaddr,fork EXEC:/bin/cat </dev/null &
server=$!
sleep .35
kill -0 "$server"
call() {
    size=$(printf '%s' "$3" | wc -c | tr -d ' ')
    printf '%s %s HTTP/1.0\r\nHost: 127.0.0.1:8788\r\nConnection: close\r\nContent-Type: application/json\r\nX-LAN-Steward: 1\r\nContent-Length: %s\r\n\r\n%s' "$1" "$2" "$size" "$3" |
        su-exec 10001:10001 socat -t3 STDIO UNIX-CONNECT:/run/console/steward.sock > /tmp/http
    grep -Eq '^HTTP/1[.][01] 200' /tmp/http || { tail -1 /tmp/http | head -c 220;exit 1; }
}
snapshot() {
    call GET /api/quotas ''
    grep -o '"inspection":{[^}]*}' /tmp/http || echo 'No inspection API'
    grep -o '"reason":"[^"]*","confirmed":[a-z]*' /tmp/http
}
value() {
    grep -o "\"$1\":[^,}]*" /tmp/http | tail -1 | cut -d: -f2 | tr -d '"'
}
fixture() {
    mkfifo "/tmp/input-$1"
    socat -t2 - "TCP4:198.51.100.85:443,so-bindtodevice=near,bind=192.0.2.$2:$1,connect-timeout=4,nodelay" \
        < "/tmp/input-$1" > "/tmp/output-$1" &
}
response() {
    for n in $(seq 1 35); do
        if grep -aq "$2" "/tmp/output-$1";then return 0;fi
        sleep .1
    done
    echo "Missing echo $1/$2" >&2
    exit 1
}
tls() {
    printf '%s' '@@HELLO@@' | base64 -d
}
http() {
    printf 'GET / HTTP/1.1\r\nHost: lesson.example.org\r\n\r\n'
}
if [ "$session_mode" = off ]; then
    call POST /api/quotas/save '{"id":"","clients":["192.0.2.20"],"apps":["NetFlix"],"daily_seconds":300,"session_seconds":100,"rest_seconds":12,"threshold_bps":1,"enabled":true,"clock":"elapsed"}'
else
    standalone_quota
    standalone_dns
fi
policy=$(value id)
test -n "$policy"
snapshot
fixture 41220 20
exec 6>/tmp/input-41220
tls >&6
response 41220 v11-reading
learning() {
    fixture 41221 20
    exec 7>/tmp/input-41221
    http >&7
    response 41221 lesson.example
}
if [ "$session_mode" = off ]; then learning; fi
fixture 41222 21
exec 8>/tmp/input-41222
tls >&8
response 41222 v11-reading
if [ "$session_mode" = off ]; then
    echo 'PASS gateway transport: no DNS, three connections to one remote IPv4:port, independent outbound and echoed traffic'
    for i in $(seq 1 16); do
        sleep 1
        printf 'activity-%s\n' "$i" >&6
        call GET /api/quotas ''
        if [ "$(value deadline)" -gt 0 ] && [ "$(value used)" -gt 0 ];then break;fi
    done
    snapshot
    grep -q '"enabled":true,"ready":true' /tmp/http
    test "$(value identified)" -ge 2
    test "$(value tracked)" -ge 2
    test "$(value deadline)" -gt 0
    test "$(value used)" -gt 0
    echo "PASS no-DNS quota metering: $(value used)s active"
    call POST /api/quotas/rest "{\"id\":\"$policy\"}"
else
    standalone_activity
fi
for i in $(seq 1 25); do
    call GET /api/quotas ''
    if [ "$(value confirmed)" = true ] && [ "$(value reason)" = rest ];then break;fi
    sleep .1
done
snapshot
grep -Fq '"app_connections":{"'"$test_app"'":1}' /tmp/http
grep -Fq '"app_flows":{"'"$test_app"'":0}' /tmp/http
test "$(value confirmed)" = true
test "$(value denied)" = 1
nft -n list set ip lan_steward denied_connections
nft -n list set ip lan_steward denied_connections | grep -F '192.0.2.20 . 198.51.100.85 . 6 . 41220 . 443'
if nft -n list set ip lan_steward denied_flows | grep -F '198.51.100.85';then echo 'Overbroad pair detected' >&2;exit 1;fi
if [ "$session_mode" != off ]; then
    learning
    echo 'PASS new same-IP HTTP learning flow during confirmed rest'
fi
blocked() {
    nft list chain ip lan_steward transit | awk '/ls_l7_out/ {for(i=1;i<NF;i++)if($i=="packets"){print $(i+1);exit}}'
}
prior=$(blocked)
printf 'blocked-payload\n' >&6
printf 'class-still-works\n' >&7
printf 'other-client-still-works\n' >&8
response 41221 class-still-works
response 41222 other-client-still-works
sleep .35
test "$(blocked)" -gt "$prior"
if grep -aq 'blocked-payload' /tmp/output-41220; then echo 'Blocked traffic leaked' >&2;exit 1;fi
echo "PASS existing TLS blocked, same-IP learning connection and second device available; outbound drops increased $(blocked)"
fixture 41223 20
exec 9>/tmp/input-41223
tls >&9
for i in $(seq 1 30); do
    call GET /api/quotas ''
    if [ "$(value denied)" = 2 ];then break;fi
    sleep .1
done
snapshot
test "$(value denied)" = 2
grep -Fq '"app_connections":{"'"$test_app"'":2}' /tmp/http
nft -n list set ip lan_steward denied_connections | grep -F '192.0.2.20 . 198.51.100.85 . 6 . 41223 . 443'
printf 'new-flow-blocked\n' >&9
sleep .45
if grep -aq 'new-flow-blocked' /tmp/output-41223;then echo 'New denied payload leaked' >&2;exit 1;fi
echo "PASS new TLS tuple blocked during break"
for i in $(seq 1 19); do
    sleep 1
    call GET /api/quotas ''
    if [ "$(value denied)" = 0 ] && [ -z "$(value reason)" ];then break;fi
done
snapshot
test "$(value denied)" = 0
test -z "$(value reason)"
if nft -n list set ip lan_steward denied_connections |grep -F '198.51.100.85';then echo 'Lingering tuple' >&2;exit 1;fi
fixture 41224 20
exec 5>/tmp/input-41224
tls >&5
response 41224 v11-reading
/usr/local/bin/entrypoint health
echo 'PASS DPI end-to-end: original source metering, shared-IP tuple enforcement, new TLS while blocked, separate client, automatic recovery'
# End a second break explicitly without clearing the recorded usage.
call POST /api/quotas/rest "{\"id\":\"$policy\"}"
test "$(value reason)" = rest
until_second=$(value rest_until)
before_resume=$(value used)
test "$until_second" -gt "$(date +%s)"
test "$before_resume" -gt 0
call POST /api/quotas/resume "{\"id\":\"$policy\",\"rest_until\":$until_second}"
call GET /api/quotas ''
test "$(value rest_until)" = 0
test "$(value used)" = "$before_resume"
test "$(value denied)" = 0
test -z "$(value reason)"
fixture 41225 20
exec 4>/tmp/input-41225
tls >&4
response 41225 v11-reading
echo 'PASS manual end of current break, unchanged daily usage and restored forwarding'

# Provider cache: a burst covers playback while the connection is silent
# ("fake offline"), and then a reconnect continues from cache ("fake
# disconnect"). Both intervals must be estimated on the next video signal.
call POST /api/quotas/delete "{\"id\":\"$policy\"}"
call POST /api/quotas/save "{\"id\":\"\",\"clients\":[\"192.0.2.20\"],\"apps\":[\"$test_app\"],\"daily_seconds\":300,\"session_seconds\":0,\"rest_seconds\":0,\"threshold_bps\":1,\"enabled\":true,\"clock\":\"traffic\",\"video_app\":\"$test_app\",\"video_gap_seconds\":20}"
cache_policy=$(value id)
# Establish the empty baseline sample before sending the first cache burst.
sleep 1.2
fixture 41320 20
exec 3>/tmp/input-41320
tls >&3
response 41320 v11-reading
dd if=/dev/zero bs=65536 count=2 2>/dev/null >&3
for attempt in $(seq 1 30); do
    sleep .2
    call GET /api/quotas ''
    if [ "$(value used)" -gt 0 ]; then break; fi
done
sleep 1
call GET /api/quotas ''
base_used=$(value used)
base_est=$(value estimated_today)
[ "$base_used" -gt 0 ] || { echo 'first cache burst did not charge' >&2; exit 1; }
echo "Cache burst 1 metered: used=$base_used; pausing 6s with connection open"
sleep 6
call GET /api/quotas ''
[ "$(value pending_seconds)" -ge 3 ] || { echo 'pending_seconds did not accumulate during cache pause' >&2; exit 1; }
dd if=/dev/zero bs=65536 count=2 2>/dev/null >&3
for attempt in $(seq 1 15); do
    sleep .5
    call GET /api/quotas ''
    used_after=$(value used)
    est_after=$(value estimated_today)
    if [ "$est_after" -gt "$base_est" ] && [ "$used_after" -ge "$((base_used+3))" ]; then break; fi
done
[ "$est_after" -gt "$base_est" ] || { echo 'fake-offline cached gap was not estimated' >&2; exit 1; }
[ "$used_after" -ge "$((base_used+3))" ] || { echo 'fake-offline cached time was not credited' >&2; exit 1; }
echo "PASS video cache fake offline: used $base_used -> $used_after, estimated $est_after"

exec 3>&-
sleep .4
call GET /api/quotas ''
disc_used=$(value used)
disc_est=$(value estimated_today)
sleep 5
fixture 41321 20
exec 3>/tmp/input-41321
tls >&3
response 41321 v11-reading
dd if=/dev/zero bs=65536 count=2 2>/dev/null >&3
for attempt in $(seq 1 15); do
    sleep .5
    call GET /api/quotas ''
    used_resume=$(value used)
    est_resume=$(value estimated_today)
    if [ "$used_resume" -ge "$((disc_used+3))" ] && [ "$est_resume" -gt "$disc_est" ]; then break; fi
done
[ "$est_resume" -gt "$disc_est" ] || { echo 'fake-disconnect cached gap was not estimated' >&2; exit 1; }
[ "$used_resume" -ge "$((disc_used+3))" ] || { echo 'fake-disconnect cached time was not credited' >&2; exit 1; }
echo "PASS video cache fake disconnect: used $disc_used -> $used_resume, estimated $est_resume"

if [ "$session_mode" != off ]; then
    # Local session mode: a cached pause spanning several empty windows and a
    # reconnect must still confirm the preceding active window with one
    # bridged silence interval.
    call POST /api/quotas/delete "{\"id\":\"$cache_policy\"}"
    call POST /api/quotas/save "{\"id\":\"\",\"clients\":[\"192.0.2.20\"],\"apps\":[\"$test_app\"],\"daily_seconds\":300,\"session_seconds\":120,\"rest_seconds\":10,\"threshold_bps\":32768,\"enabled\":true,\"clock\":\"traffic\"}"
    sleep 1.2
    dd if=/dev/zero bs=65536 count=2 2>/dev/null >&3
    sleep 1
    exec 3>&-
    sleep 12
    fixture 41322 20
    exec 3>/tmp/input-41322
    tls >&3
    response 41322 v11-reading
    dd if=/dev/zero bs=65536 count=2 2>/dev/null >&3
    for attempt in $(seq 1 40); do
        sleep .5
        call GET /api/quotas ''
        session_est=$(value estimated_seconds)
        if [ "$session_est" -ge 10 ]; then break; fi
    done
    [ "$session_est" -ge 10 ] || { echo 'local session did not bridge cache pause after reconnect' >&2; exit 1; }
    echo "PASS local session cache pause and reconnect: estimated ${session_est}s"
fi
