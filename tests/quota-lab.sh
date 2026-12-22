#!/bin/sh
set -eu
test -x /usr/local/bin/entrypoint
test "$(id -u)" = 0
test "$(ip -4 -o route show default)" = ""
test "$(ip -o link show | wc -l)" = 1
ip link add qa0 type veth peer name peer0
ip link set qa0 up
ip link set peer0 up
ip addr add 192.0.2.9/24 dev qa0
ip addr add 192.0.2.53/32 dev lo
ip neigh replace 192.0.2.3 lladdr "$(cat /sys/class/net/peer0/address)" nud permanent dev qa0
ip route add default via 192.0.2.2 dev qa0
# The lab VRF and conntrack separation are fixtures, not gateway-owned state.
ip link add endplane type vrf table 1041
ip link set endplane up
ip link set peer0 master endplane
nft -f - <<'END_ZONE'
add table ip qa_lab
add chain ip qa_lab inzone { type filter hook prerouting priority raw; }
add rule ip qa_lab inzone iifname "qa0" ct zone set 42
add chain ip qa_lab outzone { type filter hook output priority raw; }
add rule ip qa_lab outzone udp sport 1053 ct zone set 42
add rule ip qa_lab outzone tcp sport 1053 ct zone set 42
END_ZONE
ip -4 route show > /tmp/before.route
ip -4 rule show > /tmp/before.rule
nft list tables > /tmp/before.nft
echo "Namespace forwarding and redirects"
cat /proc/sys/net/ipv4/conf/qa0/forwarding /proc/sys/net/ipv4/conf/qa0/send_redirects /proc/sys/net/ipv4/conf/all/send_redirects
test "$(cat /proc/sys/net/ipv4/conf/qa0/forwarding)" = 1
test "$(cat /proc/sys/net/ipv4/conf/qa0/send_redirects)" = 0
test "$(cat /proc/sys/net/ipv4/conf/all/send_redirects)" = 0
cat > /tmp/test.json <<'CONFIG'
{"interface":"qa0","address":"192.0.2.9/24","upstream":"192.0.2.3","clients":["192.0.2.20","192.0.2.21"],"dns":"192.0.2.53","budget":12,"hosts":{}}
CONFIG
if [ -w /app ]; then cp /tmp/test.json /app/config.json; else su-exec 10001:10001 cp /tmp/test.json /app/config.json; fi
cat > /tmp/respond <<'SCRIPT'
#!/bin/sh
set -eu
if [ "$1" = tcp ]; then
    dd bs=1 count=2 of=/dev/null 2>/dev/null
    printf '\000\062' > "/tmp/out$$"
else
    : > "/tmp/out$$"
fi
{
    dd bs=1 count=2 2>/dev/null
    dd bs=1 count=10 of=/dev/null 2>/dev/null
    printf '\201\200\000\001\000\001\000\000\000\000'
    dd bs=1 count=22 2>/dev/null
    # Compressed owner, A/IN, TTL 8, RDATA 198.51.100.85.
    printf '\300\014\000\001\000\001\000\000\000\010\000\004\306\063\144\125'
} >> "/tmp/out$$"
cat "/tmp/out$$"
SCRIPT
socat UDP4-RECVFROM:53,bind=192.0.2.53,fork EXEC:'sh /tmp/respond udp' &
socat TCP4-LISTEN:53,bind=192.0.2.53,fork,reuseaddr EXEC:'sh /tmp/respond tcp' &

trap 'cat /tmp/entry.log' EXIT
start_gateway() {
    ip neigh replace 192.0.2.3 lladdr "$(cat /sys/class/net/peer0/address)" nud permanent dev qa0
    /usr/local/bin/entrypoint gateway </dev/null >>/tmp/entry.log 2>&1 &
    pid=$!
    for i in $(seq 1 110); do
        kill -0 "$pid"
        if [ -f /run/gateway-ready ] && [ -s /run/lan-meter-ready ] &&
           nft list table ip lan_steward >/dev/null 2>&1 && ! nft list table ip lan_steward_guard >/dev/null 2>&1 &&
           su-exec 10001:10001 sh -c 'test -S /run/console/steward.sock'; then break; fi
        sleep 0.2
    done
    nft list table ip lan_steward >/dev/null
    /usr/local/bin/entrypoint health
    ss -4 -H -lnut
    if ss -4 -H -lnut | grep -Eq ':(8787|8788) '; then echo 'unexpected console TCP port'; exit 1; fi
    perm=$(su-exec 10001:10001 stat -c '%u:%a' /run/console/steward.sock)
    echo "Console socket ownership $perm"
    test "$perm" = 10001:600
    ip -4 rule show
    ip -4 route get 198.51.100.19 from 192.0.2.20 iif qa0 mark 0x4c530101 | grep 'via 192.0.2.3 dev qa0 table 53753'
    ip -4 route get 198.51.100.19 from 192.0.2.31 iif qa0 | grep 'via 192.0.2.2 dev qa0'
    ip -4 route show > /tmp/after.route
    cmp /tmp/before.route /tmp/after.route
    ip addr add 192.0.2.20/24 dev peer0
    ip addr add 192.0.2.21/24 dev peer0
    ip addr add 192.0.2.31/24 dev peer0
    ip addr add 198.51.100.19/32 dev peer0
    ip neigh replace 192.0.2.9 lladdr "$(cat /sys/class/net/qa0/address)" nud permanent dev peer0
    ip neigh replace 192.0.2.20 lladdr "$(cat /sys/class/net/peer0/address)" nud permanent dev qa0
    ip neigh replace 192.0.2.21 lladdr "$(cat /sys/class/net/peer0/address)" nud permanent dev qa0
    ip neigh replace 192.0.2.31 lladdr "$(cat /sys/class/net/peer0/address)" nud permanent dev qa0
    ip route add default via 192.0.2.9 dev peer0 table 1041
    ip -4 rule show
    ip route get 198.51.100.85 from 192.0.2.20 vrf endplane
}
stop_gateway() {
    # The supervisor checks that no simulated client is a local address on boot.
    # Keep the lab VRF and its kernel-managed l3mdev rule intact throughout.
    ip route del default via 192.0.2.9 dev peer0 table 1041
    ip -4 addr flush dev peer0 scope global
    kill -TERM "$pid"
    wait "$pid" || { code=$?; test "$code" = 143; }
    ip -4 rule show > /tmp/rule
    ip -4 route show > /tmp/route
    nft list tables > /tmp/tables
    cmp /tmp/before.route /tmp/route
    cmp /tmp/before.rule /tmp/rule
    cmp /tmp/before.nft /tmp/tables
    test ! -d /run/lan-steward-gateway
    test ! -e /run/gateway-ready
    if ss -4 -H -lnut | grep -q '192.0.2.9:1053'; then echo 'leaked DNS listener'; exit 1; fi
    test ! -e /run/lan-meter-ready
    test -s /tmp/before.rule
    ip rule show | grep -q 'l3mdev'
    echo "Supervisor stopped and gateway-owned rules cleared"
}
call() {
    method=$1
    path=$2
    body=$3
    size=$(printf %s "$body" | wc -c | tr -d ' ')
    # HTTP/1.0 with Connection: close keeps large JSON responses unchunked.
    { printf '%s %s HTTP/1.0\r\nHost: 127.0.0.1:8788\r\nConnection: close\r\nContent-Type: application/json\r\nX-LAN-Steward: 1\r\nContent-Length: %s\r\n\r\n%s' "$method" "$path" "$size" "$body"; } | su-exec 10001:10001 socat -t5 STDIO UNIX-CONNECT:/run/console/steward.sock > /tmp/http
    grep -Eq '^HTTP/1[.][01] 200' /tmp/http || { tail -n 1 /tmp/http | head -c 360; exit 1; }
}
query() {
    transport=$1
    source_ip=192.0.2.$2
    expected=$3
    host=edge.netflix.com
    if [ "$transport" = udp ]; then
        dest="UDP4:198.51.100.52:53,bind=$source_ip,so-bindtodevice=endplane"
        offset=4
    else
        dest="TCP4:198.51.100.52:53,bind=$source_ip,so-bindtodevice=endplane,connect-timeout=2"
        offset=6
    fi
    {
        if [ "$transport" = tcp ]; then printf '\000\042'; fi
        printf '\022\064\001\000\000\001\000\000\000\000\000\000\004edge\007netflix\003com\000\000\001\000\001'
    } > /tmp/request
    socat -T2 -t1 STDIO "$dest" </tmp/request > /tmp/result
    test "$(wc -c < /tmp/result)" -ge 34 || { echo "Missing DNS reply $transport $source_ip"; exit 1; }
    code=$(od -An -tu1 /tmp/result | awk -v i="$offset" 'NR==1 { print $i%16 }')
    echo "$transport DNS client $2 $host RCODE=${code:-none}, expected=$expected"
    test "$code" = "$expected"
    if [ "$expected" = 0 ]; then
        bytes=$(tail -c 4 /tmp/result | od -An -tu1 | awk '{print $1 "." $2 "." $3 "." $4}')
        test "$bytes" = 198.51.100.85 || { echo "Unexpected A record $bytes"; exit 1; }
    fi
}
# Only this temporary container has addresses in the reserved test networks.
fail() {
    echo "FAIL $*" >&2
    nft list table ip lan_steward >&2
    exit 1
}
read_quota() {
    call GET /api/quotas ''
    grep -q '"mode":"gateway"' /tmp/http || fail 'gateway mode required'
    grep -Fq "\"meter\":\"$STEWARD_METER\"" /tmp/http || fail 'wrong sampling backend'
    grep -Fq "\"apps\":[\"$netflix\"]" /tmp/http || fail 'expected one assigned application'
    grep -Fq '"clients":["192.0.2.20"]' /tmp/http || fail 'expected one assigned client'
    grep -Eq '"session_seconds":24[,}]' /tmp/http || fail 'expected 24s per session'
    deadline=$(value deadline)
    rest_until=$(value rest_until)
    used=$(value used)
    gaps=$(value gaps)
    healthy=$(value healthy)
    confirmed=$(value confirmed)
    reason=$(value reason)
    echo "Sample $(date -u +%T) meter=$STEWARD_METER healthy=$healthy gaps=$gaps used=$used deadline=$deadline rest_until=$rest_until reason=$reason confirmed=$confirmed"
}
value() {
    grep -o "\"$1\":[^,}]*" /tmp/http | tail -n 1 | cut -d: -f2 | tr -d '"'
}
contains_pair() {
    nft list set ip lan_steward denied_flows | grep -Fq "$1 . 198.51.100.85"
}
packets() {
    nft list table ip lan_steward | awk -v pattern="$1" '
        $0 ~ pattern { for (i=1; i<NF; i++) if ($i=="packets") { n+=$(i+1); seen=1 } }
        END { if (!seen) exit 1; print n+0 }'
}
send_payload() {
    printf 'quota synthetic application payload for client %s\n' "$1" |
        socat -u STDIN "UDP4-DATAGRAM:198.51.100.85:5041,bind=192.0.2.$1:5049,so-bindtodevice=endplane"
}
send_cache_burst() {
    dd if=/dev/zero bs=1200 count=150 2>/dev/null |
        socat -u -b 1200 STDIN "UDP4-DATAGRAM:198.51.100.85:5041,bind=192.0.2.$1:5049,so-bindtodevice=endplane"
}
pass_rule='rt (ip )?nexthop 192[.]0[.]2[.]3 .*counter packets.*accept'
block_rule='@denied_flows .*counter packets.*drop'

start_gateway
call GET /api/state ''
grep -q '"demo":false' /tmp/http
feed_revision=$(grep -o '"revision":[0-9]*' /tmp/http | head -n 1 | cut -d: -f2)
test "${feed_revision:-0}" -gt 0 || { echo 'No signed subscription snapshot active'; exit 1; }
call GET /api/catalog ''
# The top-level version is first; never capture a nested item's version.
revision=$(head -c 4096 /tmp/http | grep -o '"version":"[^"]*"' | head -n 1 | cut -d '"' -f4)
test -n "$revision" || { echo 'No catalog version'; exit 1; }
echo "Signed rule revision $feed_revision; catalog version length ${#revision}"
probe() {
    call POST /api/check "{\"client\":\"192.0.2.$1\",\"host\":\"edge.netflix.com\"}"
    grep -q "\"refused\":$2" /tmp/http
    grep -q "\"blocked\":$2" /tmp/http
}
probe 20 false
netflix=$(grep -io '"name":"netflix"' /tmp/http | head -n 1 | cut -d '"' -f4)
test -n "$netflix" || { echo 'Missing edge.netflix.com mapping in signed catalog'; exit 1; }
echo "Confirmed signed catalog mapping for $netflix"
echo "Backend $STEWARD_METER; quota duration 24 seconds, rest 12 seconds, daily limit 120 seconds"
call POST /api/quotas/save "{\"id\":\"\",\"clients\":[\"192.0.2.20\"],\"apps\":[\"$netflix\"],\"daily_seconds\":120,\"session_seconds\":24,\"rest_seconds\":12,\"threshold_bps\":1,\"enabled\":true,\"clock\":\"elapsed\"}"
for attempt in $(seq 1 20); do
    read_quota
    if [ "$healthy" = true ] && [ "$(value last_sample)" -gt 0 ]; then break; fi
    sleep 1
done
[ "$healthy" = true ] || fail 'meter did not start'
query udp 20 0
query tcp 20 0
read_quota
[ "$deadline" = 0 ] && [ "$used" = 0 ] || fail 'DNS queries alone must not start metering'
before=$(packets "$pass_rule")
for attempt in $(seq 1 16); do
    send_payload 20
    sleep 1
    read_quota
    [ "$deadline" -gt 0 ] && break
done
[ "$deadline" -gt 0 ] && [ "$used" -gt 0 ] || fail 'no measured application traffic or deadline'
[ "$(packets "$pass_rule")" -gt "$before" ] || fail 'initial packets not forwarded through configured upstream'
fixed=$deadline
prior_used=$used
prior_gaps=$gaps
prior_id=$(value id)
prior_pid=$pid
test -n "$prior_id"
echo "Restarting the gateway under its real entrypoint. Original deadline $fixed, used $prior_used, gaps $prior_gaps"
stop_gateway
test "$(su-exec 10001:10001 stat -c '%u:%a' /app/.state/quotas.json)" = 10001:600
# Leave a deliberate observation gap. No DNS refresh before the deadline.
sleep 4
start_gateway
[ "$pid" != "$prior_pid" ] || fail 'supervisor did not restart'
read_quota
[ "$(value id)" = "$prior_id" ] || fail 'saved policy identity changed'
[ "$deadline" = "$fixed" ] || fail 'fixed deadline did not survive restart'
[ "$gaps" -gt "$prior_gaps" ] || fail 'restart gap missing'
[ "$used" -eq "$prior_used" ] || fail 'unobserved seconds charged as activity'
[ "$(date +%s)" -lt "$fixed" ] || fail 'restart took longer than the time left in session'
[ "$reason" = "" ] || fail 'gateway blocked before the deadline'
echo "Fixed deadline restored. Service observation gap registered without extra usage."
for attempt in $(seq 1 32); do
    sleep 1
    read_quota
    [ "$used" -eq "$prior_used" ] || fail 'charged time during silent interval'
    if [ "$reason" = rest ] && [ "$confirmed" = true ] && [ "$rest_until" -gt 0 ]; then break; fi
    [ "$deadline" = "$fixed" ] || [ "$deadline" = 0 ] || fail 'deadline moved during silence'
done
[ "$(date +%s)" -ge "$fixed" ] || fail 'premature break'
[ "$reason" = rest ] && [ "$confirmed" = true ] && [ "$rest_until" -gt 0 ] || fail 'break not confirmed'
[ "$rest_until" -ge "$((fixed+12))" ] || fail 'rest shortened by restart'
end=$rest_until
assert_blocked() {
    contains_pair 192.0.2.20 || fail 'previously resolved address lost before rest ended'
    if contains_pair 192.0.2.21; then fail 'restriction leaked to the other device'; fi
    denied=$(packets "$block_rule") || fail 'missing drop counters'
    accepted=$(packets "$pass_rule")
    send_payload 20
    sleep 0.2
    [ "$(packets "$block_rule")" -gt "$denied" ] || fail 'prior flow did not hit the dedicated drop rule'
    [ "$(packets "$pass_rule")" -eq "$accepted" ] || fail 'restricted payload forwarded'
    echo "Verified drop on retained IP. $((end-$(date +%s))) seconds until rest ends."
}
nft list set ip lan_steward denied_flows
assert_blocked
query udp 20 5
query tcp 20 5
query udp 21 0
accepted=$(packets "$pass_rule")
send_payload 21
sleep 0.2
[ "$(packets "$pass_rule")" -gt "$accepted" ] || fail 'second device unexpectedly restricted'
accepted=$(packets "$pass_rule")
printf 'same client unrelated destination\n' |
    socat -u STDIN 'UDP4-DATAGRAM:198.51.100.86:5041,bind=192.0.2.20:5051,so-bindtodevice=endplane'
sleep 0.2
[ "$(packets "$pass_rule")" -gt "$accepted" ] || fail 'same-client unrelated payload restricted'
echo "Other device and unrelated destination on selected client are unaffected."
# The original 8s DNS answer TTL and the traffic lease retention are both challenged.
while [ "$(date +%s)" -lt "$((end-3))" ]; do
    contains_pair 192.0.2.20 || fail 'restriction released early'
    sleep 0.5
done
[ "$(date +%s)" -lt "$end" ] || fail 'missed late-break check'
assert_blocked
nft list table ip lan_steward | grep -E 'denied_flows|nexthop'
for attempt in $(seq 1 16); do
    sleep 1
    read_quota
    if [ -z "$reason" ] && [ "$rest_until" = 0 ] && ! contains_pair 192.0.2.20; then break; fi
done
[ -z "$reason" ] && [ "$rest_until" = 0 ] || fail 'rest not completed'
[ "$used" -eq "$prior_used" ] || fail 'daily use changed during rest or restart'
nft list set ip lan_steward denied_flows
if contains_pair 192.0.2.20; then fail 'nft flow not released'; fi
query udp 20 0
query tcp 20 0
accepted=$(packets "$pass_rule")
send_payload 20
sleep 0.2
[ "$(packets "$pass_rule")" -gt "$accepted" ] || fail 'forwarding did not recover after rest'
echo 'DNS and data forwarding restored'

# Manual blocks must also reach DNS-derived IP scope in the default
# no-classifier gateway, not only return REFUSED for new queries.
call GET '/api/state?client=192.0.2.21' ''
block_version=$(head -c 4096 /tmp/http | grep -o '"version":"[^"]*"' | head -n 1 | cut -d '"' -f4)
test -n "$block_version"
call POST /api/blocks/batch "{\"client\":\"192.0.2.21\",\"version\":\"$block_version\",\"expected\":[],\"block\":[\"$netflix\"],\"unblock\":[]}"
for attempt in $(seq 1 20); do
    if contains_pair 192.0.2.21; then break; fi
    sleep .2
done
contains_pair 192.0.2.21 || fail 'manual block did not reach denied_flows'
block_before=$(packets "$block_rule" 2>/dev/null || echo 0)
pass_before=$(packets "$pass_rule")
send_payload 21
sleep .2
block_after=$(packets "$block_rule" 2>/dev/null || echo 0)
pass_after=$(packets "$pass_rule")
[ "$block_after" -gt "$block_before" ] || fail 'manual block payload did not hit drop rule'
[ "$pass_after" -eq "$pass_before" ] || fail 'manual block payload leaked upstream'
query udp 21 5
query tcp 21 5
call POST /api/blocks/batch "{\"client\":\"192.0.2.21\",\"version\":\"$block_version\",\"expected\":[\"$netflix\"],\"block\":[],\"unblock\":[\"$netflix\"]}"
for attempt in $(seq 1 20); do
    if ! contains_pair 192.0.2.21; then break; fi
    sleep .2
done
if contains_pair 192.0.2.21; then fail 'manual unblock left IP pair enforced'; fi
query udp 21 0
query tcp 21 0
pass_before=$(packets "$pass_rule")
send_payload 21
sleep .2
[ "$(packets "$pass_rule")" -gt "$pass_before" ] || fail 'forwarding did not recover after manual unblock'
echo 'PASS manual block and category-independent IP scope in default gateway'

# Cached video: one burst, a long silent pause (fake offline) longer than the
# original DNS TTL/30s retention, then another burst. The gap must be
# retroactively estimated and charged.
call POST /api/quotas/delete "{\"id\":\"$prior_id\"}"
query udp 21 0
call POST /api/quotas/save "{\"id\":\"\",\"clients\":[\"192.0.2.21\"],\"apps\":[\"$netflix\"],\"daily_seconds\":300,\"session_seconds\":0,\"rest_seconds\":0,\"threshold_bps\":1024,\"enabled\":true,\"clock\":\"traffic\",\"video_app\":\"$netflix\",\"video_gap_seconds\":60}"
# Let one empty meter sample establish the policy baseline before the burst.
sleep 1.2
send_cache_burst 21
for attempt in $(seq 1 20); do
    sleep .2
    call GET /api/quotas ''
    if [ "$(value used)" -gt 0 ]; then break; fi
done
sleep 1
call GET /api/quotas ''
base_used=$(value used)
base_est=$(value estimated_today)
[ "$base_used" -gt 0 ] || fail 'first cache burst was not metered'
echo "Video cache first burst metered: used=$base_used; pausing 32s with no packets"
sleep 32
call GET /api/quotas ''
pending=$(value pending_seconds)
echo "Cached pause pending seconds: $pending"
[ "$pending" -ge 20 ] || fail 'pending cached seconds did not accumulate'
send_cache_burst 21
for attempt in $(seq 1 15); do
    sleep 1
    call GET /api/quotas ''
    used_after=$(value used)
    est_after=$(value estimated_today)
    if [ "$est_after" -gt "$base_est" ] && [ "$used_after" -ge "$((base_used+20))" ]; then break; fi
done
[ "$est_after" -gt "$base_est" ] || fail 'cached pause was not estimated on resume'
[ "$used_after" -ge "$((base_used+20))" ] || fail 'cached pause time was not credited'
echo "PASS video cache fake offline: used $base_used -> $used_after, estimated $est_after"

stop_gateway
echo 'PASS supervisor restart, fixed deadline, persisted gap, no backfill, short-TTL flow block throughout rest, scoped access and recovery'
