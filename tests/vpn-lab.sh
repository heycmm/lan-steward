#!/bin/sh
set -eu
# Only run in the empty namespace created by vpn.sh, never on a host interface.
test "$(id -u)" = 0
test -x /usr/local/bin/entrypoint
test "$(ip -o link show | wc -l)" = 1
test -z "$(ip -4 -o route show default)"
test "$STEWARD_OBSERVE_ONLY" = true
test "$STEWARD_LOCAL_SESSION" = compare
trap 'if [ "$?" != 0 ]; then tail -20 /tmp/entry.log; ip -4 rule; ip -4 route show table main; nft -n list table ip qa_lab; nft -n list table ip lan_steward; fi' EXIT
: >/tmp/entry.log

# Model the already-decapsulated packet on the VPN router's LAN interface.
# The gateway sees the original phone IP and the router's Ethernet source.
ip link add router type vrf table 1042
ip link add far type vrf table 1043
ip link set router up
ip link set far up
# Keep the synthetic switch out of IPv4 prerouting; only qa0 receives
# the routed packet in this namespace, just as in a one-armed deployment.
ip link add qa0 type veth peer name fabric0
ip link set fabric0 up
ip link set qa0 up
for side in router0 upstream0; do
    ip link add link fabric0 name "$side" type macvlan mode bridge
    ip link set "$side" up
done
ip link set router0 master router
ip link set upstream0 master far
ip addr add 192.0.2.9/24 dev qa0
ip neigh replace 192.0.2.2 lladdr "$(cat /sys/class/net/router0/address)" nud permanent dev qa0
ip neigh replace 192.0.2.3 lladdr "$(cat /sys/class/net/upstream0/address)" nud permanent dev qa0
# A different default forces the gateway to install the correct /32 return route.
ip route add default via 192.0.2.1 dev qa0

nft -f - <<'ZONE'
add table ip qa_lab
add chain ip qa_lab inzone { type filter hook prerouting priority raw; }
add rule ip qa_lab inzone iifname "qa0" ct zone set 42
add rule ip qa_lab inzone iifname "upstream0" ct zone set 43
add rule ip qa_lab inzone iifname "qa0" ip saddr 192.168.255.3 tcp dport 443 counter comment "original"
add rule ip qa_lab inzone iifname "upstream0" ip saddr 192.0.2.9 tcp dport 443 counter comment "translated"
add rule ip qa_lab inzone iifname "router0" ip daddr 192.168.255.3 tcp sport 443 counter comment "returned"
add rule ip qa_lab inzone iifname "qa0" ip saddr 192.168.255.4 udp dport 5044 counter comment "other_peer"
add rule ip qa_lab inzone iifname "upstream0" udp dport 5044 counter drop comment "other_forwarded"
add chain ip qa_lab outzone { type filter hook output priority raw; }
add rule ip qa_lab outzone tcp sport 443 ct zone set 43
add rule ip qa_lab outzone udp sport 53 ct zone set 43
add rule ip qa_lab outzone ip saddr 192.0.2.9 udp sport 1053 ct zone set 42
add rule ip qa_lab outzone ip saddr 192.0.2.9 ip daddr 192.0.2.3 udp dport 53 ct zone set 42
ZONE
# VRFs take precedence over unrelated local addresses. Preserve gateway DNAT.
ip rule add pref 2000 lookup local
ip rule del pref 0
ip rule add pref 0 iif qa0 to 192.0.2.9/32 lookup local
/usr/local/bin/entrypoint gateway </dev/null >/tmp/entry.log 2>&1 &
pid=$!
for i in $(seq 1 110); do
    kill -0 "$pid"
    if [ -f /run/gateway-ready ] && [ -s /run/lan-meter-ready ] &&
        ! nft list table ip lan_steward_guard >/dev/null 2>&1; then break; fi
    sleep .2
done
/usr/local/bin/entrypoint health
ip addr add 192.168.255.3/32 dev router0
ip addr add 192.168.255.4/32 dev router0
ip addr add 192.0.2.2/24 dev router0
ip addr add 192.0.2.3/24 dev upstream0
ip addr add 198.51.100.85/32 dev upstream0
for dev in router0 upstream0; do
    ip neigh replace 192.0.2.9 lladdr "$(cat /sys/class/net/qa0/address)" nud permanent dev "$dev"
done
ip route add default via 192.0.2.9 dev router0 table 1042
ip route get 198.51.100.85 from 192.168.255.3 iif qa0 mark 0x4c530101 | grep 'via 192.0.2.3 dev qa0'
ip route get 192.168.255.3 | grep 'via 192.0.2.2 dev qa0'
echo 'PASS upstream via .3 and return via VPN router .2 with unrelated default .1'

call() {
    size=$(printf '%s' "$3" | wc -c | tr -d ' ')
    printf '%s %s HTTP/1.0\r\nHost: 127.0.0.1:8788\r\nConnection: close\r\nContent-Type: application/json\r\nX-LAN-Steward: 1\r\nContent-Length: %s\r\n\r\n%s' "$1" "$2" "$size" "$3" |
        su-exec 10001:10001 socat -t3 STDIO UNIX-CONNECT:/run/console/steward.sock > /tmp/http
    grep -Eq "^HTTP/1[.][01] $4 " /tmp/http || { head -1 /tmp/http; tail -1 /tmp/http | cut -c1-160; exit 1; }
}
value() {
    grep -o "\"$1\":[^,}]*" /tmp/http | tail -1 | cut -d: -f2 | tr -d '"'
}
policy_body='"clients":["192.168.255.3"],"apps":["NetFlix"],"session_seconds":0,"rest_seconds":0,"threshold_bps":32768,"enabled":true,"clock":"traffic"'
call POST /api/quotas/save '{"id":"","daily_seconds":0,'"$policy_body"'}' 200
policy=$(value id)
test -n "$policy"
test "$(value observe_only)" = true
grep -Fq '"clients":["192.168.255.3"]' /tmp/http
test "$(value local_session_mode)" = compare
test "$(value daily_seconds)" = 0
test "$(value session_seconds)" = 0
call POST /api/quotas/save '{"id":"'"$policy"'","daily_seconds":1,'"$policy_body"'}' 409
call POST /api/quotas/rest "{\"id\":\"$policy\"}" 403
call GET /api/state '' 200
version=$(value version)
test -n "$version"
call POST /api/block "{\"client\":\"192.168.255.3\",\"name\":\"NetFlix\",\"version\":\"$version\",\"action\":\"block\"}" 403
call POST /api/policy "{\"client\":\"192.168.255.3\",\"category\":\"休闲娱乐\",\"version\":\"$version\",\"action\":\"pause\"}" 403
echo 'PASS observation accepts unlimited timing, refuses quota limits, rest, app block and category pause'

# The synthetic DNS upstream mirrors the question and returns 198.51.100.85.
cat >/tmp/answer <<'DNS'
set -eu
{
    dd bs=1 count=2 2>/dev/null
    dd bs=1 count=10 of=/dev/null 2>/dev/null
    printf '\201\200\000\001\000\001\000\000\000\000'
    dd bs=1 count=22 2>/dev/null
    printf '\300\014\000\001\000\001\000\000\000\170\000\004\306\063\144\125'
} >/tmp/answer.bin
cat /tmp/answer.bin
DNS
socat -T5 UDP4-RECVFROM:53,bind=192.0.2.3,so-bindtodevice=far,reuseaddr EXEC:'sh /tmp/answer' </dev/null &
sleep .2
printf '\022\064\001\000\000\001\000\000\000\000\000\000\004edge\007netflix\003com\000\000\001\000\001' |
    socat -T3 -t1 STDIO UDP4:192.0.2.9:53,bind=192.168.255.3,so-bindtodevice=router >/tmp/reply
test "$(tail -c4 /tmp/reply | od -An -tu1 | awk '{print $1 "." $2 "." $3 "." $4}')" = 198.51.100.85
echo 'PASS routed phone DNS resolved through the isolated gateway'

printf 'unlisted-peer' | socat -u STDIN UDP4-DATAGRAM:198.51.100.85:5044,bind=192.168.255.4,so-bindtodevice=router
socat TCP4-LISTEN:443,bind=198.51.100.85,so-bindtodevice=far,reuseaddr,fork EXEC:/bin/cat </dev/null &
server=$!
sleep .25
kill -0 "$server"
mkfifo /tmp/input
socat -t2 - TCP4:198.51.100.85:443,so-bindtodevice=router,bind=192.168.255.3:41220,connect-timeout=4,nodelay </tmp/input >/tmp/output &
exec 6>/tmp/input
printf '%s' "$QA_HELLO" | base64 -d >&6
for i in $(seq 1 32); do
    if grep -aq 'edge.netflix.com' /tmp/output; then break; fi
    sleep .2
done
grep -aq 'edge.netflix.com' /tmp/output
nft -n list chain ip qa_lab inzone >/tmp/counts
for counter in original translated returned other_peer; do
    grep -E "counter packets [1-9][0-9]* .*comment \"$counter\"" /tmp/counts
done
grep 'counter packets 0 .*comment "other_forwarded"' /tmp/counts
echo 'PASS VPN phone TCP round trip via SNAT, second routed address excluded'

for i in $(seq 1 45); do
    call GET /api/quotas '' 200
    if [ "$(value estimated_seconds)" -ge 10 ]; then break; fi
    dd if=/dev/zero bs=65536 count=2 2>/dev/null >&6
    sleep .5
done
grep -o '"session":{[^}]*}' /tmp/http
test "$(value estimated_seconds)" -ge 10
test "$(value charged_seconds)" = "$(value used)"
test "$(value used)" -gt 0
test "$(value conflict)" = false
test "$(value healthy)" = true
test "$(value tracked)" -ge 1
test "$(value denied)" = 0
test "$(value reason)" = ""
echo 'PASS real nDPI, packet metering and C comparison, no application blocking'
# Verify a packet claiming the phone IP from the upstream's MAC is refused.
ip addr add 192.168.255.3/32 dev upstream0
ip route add 203.0.113.9/32 via 192.0.2.9 dev upstream0 table 1043
printf 'wrong-peer' | socat -u STDIN UDP4-DATAGRAM:203.0.113.9:5088,bind=192.168.255.3,so-bindtodevice=far
sleep 2.2
nft -n list chain ip lan_steward routed_guard | grep -E 'ether saddr != .*counter packets 1 .*drop'
call GET /api/quotas '' 200
test "$(value conflict)" = false
test "$(value healthy)" = true
test "$(value daily_seconds)" = 0
echo 'PASS non-router Ethernet peer cannot submit the routed address or cause a meter conflict'
kill -TERM "$pid"
wait "$pid"
test -z "$(ip -4 route show table main exact 192.168.255.3/32)"
echo 'PASS clean shutdown removed the dedicated /32 return route'
