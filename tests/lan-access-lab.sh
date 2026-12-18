#!/bin/sh
set -eu
# This fixture must run only in the disposable namespace created by lan-access.sh.
test "$(id -u)" = 0
test -x /usr/local/bin/entrypoint
test "$(ip -o link show | wc -l)" = 1
test -z "$(ip -4 -o route show default)"
test "$STEWARD_INSPECT" = ndpi
trap 'code=$?; if test "$code" != 0; then echo "Diagnostic state"; tail -20 /tmp/entry.log; nft -n list table ip lan_steward; nft -n list table ip qa_lab; ss -n -4 -t; ip -4 rule; fi' EXIT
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
add rule ip qa_lab outzone tcp sport { 443, 53 } ct zone set 43
add rule ip qa_lab outzone udp sport { 5021, 5031, 53 } ct zone set 43
add rule ip qa_lab outzone ip saddr 192.0.2.9 meta l4proto { tcp, udp } th sport 1053 ct zone set 42
add rule ip qa_lab outzone ip saddr 192.0.2.9 ip daddr 192.0.2.3 meta l4proto { tcp, udp } th dport 53 ct zone set 42
add rule ip qa_lab inzone iifname "qa0" ip daddr 203.0.113.12 counter comment "loop_received"
add rule ip qa_lab inzone iifname "upstream0" ip daddr 203.0.113.12 counter drop comment "loop_returned"
add rule ip qa_lab inzone iifname "qa0" ip daddr 203.0.113.15 counter comment "foreign_received"
add rule ip qa_lab inzone iifname "upstream0" ip daddr 203.0.113.15 counter drop comment "foreign_returned"
ZONE
# Isolated VRFs must consult their own tables before the fixture's local table.
ip rule add pref 2000 lookup local
ip rule del pref 0
# Preserve production local DNAT precedence on the gateway leg, while keeping the VRF endpoint IP separate.
ip rule add pref 0 iif qa0 to 192.0.2.9/32 lookup local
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
ip addr add 192.0.2.31/24 dev phone0
ip addr add 192.0.2.3/24 dev upstream0
ip addr add 198.51.100.85/32 dev upstream0
for ip in 20 21 31; do ip neigh replace "192.0.2.$ip" lladdr "$(cat /sys/class/net/phone0/address)" nud permanent dev qa0; done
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
socat TCP4-LISTEN:53,bind=192.0.2.3,so-bindtodevice=far,fork,reuseaddr EXEC:'sh /tmp/respond tcp' </dev/null &

socat TCP4-LISTEN:53,bind=198.51.100.85,so-bindtodevice=far,fork,reuseaddr EXEC:'sh /tmp/respond tcp' </dev/null &
query() {
    transport=$1
    source_ip=192.0.2.$2
    destination=$4
    expected=$3
    host=edge.netflix.com
    if [ "$transport" = udp ]; then
        if [ "$expected" = 0 ]; then
            listen=$destination
            if [ "$listen" = 192.0.2.9 ];then listen=192.0.2.3;fi
            socat -T5 "UDP4-RECVFROM:53,bind=$listen,so-bindtodevice=far,reuseaddr" EXEC:'sh /tmp/respond udp' </dev/null &
            sleep .12
        fi
        dest="UDP4:$destination:53,bind=$source_ip,so-bindtodevice=near"
        offset=4
    else
        dest="TCP4:$destination:53,bind=$source_ip,so-bindtodevice=near,connect-timeout=2"
        offset=6
    fi
    {
        if [ "$transport" = tcp ]; then printf '\000\042'; fi
        printf '\022\064\001\000\000\001\000\000\000\000\000\000\004edge\007netflix\003com\000\000\001\000\001'
    } > /tmp/request
    socat -T3 -t1 STDIO "$dest" </tmp/request > /tmp/result
    test "$(wc -c < /tmp/result)" -ge 34 || { echo "Missing DNS reply $transport $source_ip"; exit 1; }
    code=$(od -An -tu1 /tmp/result | awk -v i="$offset" 'NR==1 { print $i%16 }')
    echo "$transport DNS via $destination client $2 $host RCODE=${code:-none}, expected=$expected"
    test "$code" = "$expected"
    if [ "$expected" = 0 ]; then
        bytes=$(tail -c 4 /tmp/result | od -An -tu1 | awk '{print $1 "." $2 "." $3 "." $4}')
        test "$bytes" = 198.51.100.85 || { echo "Unexpected A record $bytes"; exit 1; }
    fi
}
for port in 5021 5031; do socat "UDP4-RECVFROM:$port,bind=198.51.100.85,so-bindtodevice=far" EXEC:/bin/cat </dev/null & done
sleep .3
/usr/local/bin/entrypoint health
call POST /api/quotas/save '{"id":"","clients":["192.0.2.20"],"apps":["NetFlix"],"daily_seconds":300,"session_seconds":100,"rest_seconds":120,"threshold_bps":1,"enabled":true,"clock":"elapsed"}'
policy=$(value id)
test -n "$policy"
call POST /api/quotas/rest "{\"id\":\"$policy\"}"
snapshot
test "$(value confirmed)" = true
test "$(value reason)" = rest
for proto in udp tcp; do query "$proto" 20 5 192.0.2.9; query "$proto" 20 5 198.51.100.85; done
echo 'PASS managed .20 DNS UDP/TCP blocked by its own active quota'
for user in 21 31; do
    query udp "$user" 0 192.0.2.9
    query udp "$user" 0 198.51.100.85
    query tcp "$user" 0 192.0.2.9
    query tcp "$user" 0 198.51.100.85
    printf 'GET / HTTP/1.1\r\nHost: edge.netflix.com\r\nX-Lab: client-%s\r\n\r\n' "$user" |
        socat -T3 -t1 - "TCP4:198.51.100.85:443,bind=192.0.2.$user,so-bindtodevice=near,connect-timeout=3" >/tmp/http-echo
    grep -q "client-$user" /tmp/http-echo || { echo "TCP missing $user"; exit 1; }
    printf 'udp-client-%s' "$user" |
        socat -T2 -t1 - "UDP4:198.51.100.85:50$user,bind=192.0.2.$user,so-bindtodevice=near" >/tmp/udp-echo
    test "$(cat /tmp/udp-echo)" = "udp-client-$user" || { echo "UDP missing $user"; exit 1; }
    echo "PASS ordinary .$user DNS TCP+UDP resolves; WAN TCP+UDP round trips through SNAT on same restricted hostname"
done
snapshot
grep -q '"clients":\["192.0.2.20"\]' /tmp/http
test "$(value identified)" = 0
test "$(value tracked)" = 0
test "$(value denied)" = 0
echo 'PASS ordinary sessions absent from DPI tracking, even when sending the managed target hostname'
# Introduce one off-subnet client and one synthetic return packet on the far interface.
# The isolated bridge has no external links and catches unexpected returns immediately.
ip addr add 192.0.2.30/32 dev upstream0
ip route add 203.0.113.12/32 via 192.0.2.9 dev upstream0 table 1042
ip addr add 198.18.0.4/32 dev phone0
printf 'loop-probe' | socat -u STDIN UDP4-DATAGRAM:203.0.113.12:5009,bind=192.0.2.30:55009,so-bindtodevice=far
printf 'foreign-probe' | socat -u STDIN UDP4-DATAGRAM:203.0.113.15:5010,bind=198.18.0.4:55010,so-bindtodevice=near
sleep .25
nft -n list chain ip qa_lab inzone > /tmp/counts
grep -E '(loop|foreign)_' /tmp/counts
for source in loop foreign; do
    grep -q "counter packets 1 .*comment \"${source}_received\"" /tmp/counts
    grep -q "counter packets 0 .*comment \"${source}_returned\"" /tmp/counts
done
nft -n list table ip lan_steward |grep -E 'counter packets 1 bytes 38 drop comment "ls_loop_guard"'
echo 'PASS upstream MAC return rejected despite a local source; off-subnet ingress rejected'
nft -n list chain ip lan_steward transit
/usr/local/bin/entrypoint health
call GET /api/quotas ''
prior_used=$(value used)
until=$(value rest_until)
test "$until" -gt 0
call POST /api/quotas/resume "{\"id\":\"$policy\",\"rest_until\":$until}"
snapshot
test "$(value rest_until)" = 0
test "$(value used)" = "$prior_used"
test "$(value reason)" = ""
query udp 20 0 192.0.2.9
query tcp 20 0 192.0.2.9
echo "PASS manually ended current break, daily usage preserved at $prior_used; TCP and UDP resolve"
echo 'PASS LAN end-to-end'
