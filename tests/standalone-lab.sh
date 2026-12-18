#!/bin/sh
# Functions injected into the isolated inspection fixture by inspection.sh.
standalone_quota() {
    test "$STEWARD_STANDALONE" = true
    test "$STEWARD_CONNECTION_ONLY" = true
    echo "Standalone isolated gateway: $STEWARD_METER $STEWARD_LOCAL_SESSION"
    if env | grep -Eq '^(IKUAI_|STEWARD_IKUAI_)'; then
        echo 'Router configuration is forbidden in the standalone test' >&2
        exit 1
    fi
    call GET /api/updates ''
    grep -Fq '"managed":false' /tmp/http
    call GET /api/catalog ''
    if [ "$STEWARD_LOCAL_SESSION" = enforce ]; then
        grep -q 'v11-reading-video-a.offline.example.org' /tmp/http
        echo 'PASS local-only app loaded with built-in signed rules and no external scheduler'
    fi
    case "$STEWARD_LOCAL_SESSION" in
        compare) limit=100 ;;
        enforce) limit=10 ;;
    esac
    call POST /api/quotas/save '{"id":"","clients":["192.0.2.20"],"apps":["'"$test_app"'"],"daily_seconds":300,"session_seconds":'"$limit"',"rest_seconds":12,"threshold_bps":32768,"enabled":true,"clock":"traffic"}'
    grep -Fq '"standalone":true' /tmp/http
    grep -Fq '"local_connection_only":true' /tmp/http
    grep -Fq '"clients":["192.0.2.20"]' /tmp/http
    if grep -Fq '"native":' /tmp/http; then echo 'Unexpected router binding' >&2; exit 1; fi
}

# Populate a real DNS mapping before any same-IP learning connection is
# classified. Otherwise the conflicting hostname could hide a broad IP block.
standalone_dns() {
    cat > /tmp/answer <<'DNS'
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
    sleep .15
    host=netflix
    suffix=com
    if [ "$STEWARD_LOCAL_SESSION" = enforce ];then host=example; suffix=org; fi
    printf '\022\064\001\000\000\001\000\000\000\000\000\000\004edge\007%s\003%s\000\000\001\000\001' "$host" "$suffix" >/tmp/question
    socat -T3 -t1 STDIO UDP4:192.0.2.9:53,bind=192.0.2.20,so-bindtodevice=near </tmp/question >/tmp/reply
    test "$(tail -c 4 /tmp/reply | od -An -tu1 | awk '{print $1 "." $2 "." $3 "." $4}')" = 198.51.100.85
    echo 'PASS managed DNS request resolved the shared destination'
}

# Send both directions through the actual TCP echo server. The 32 KiB/s
# threshold excludes the handshake, and no quota is seeded or backdated.
standalone_activity() {
    start=$(date +%s)
    candidate=0
    for i in $(seq 1 45); do
        call GET /api/quotas ''
        grep -Fq '"mode":"'"$STEWARD_LOCAL_SESSION"'"' /tmp/http
        if [ "$(value candidate_seconds)" -gt 0 ]; then candidate=1; fi
        if [ "$(value estimated_seconds)" -gt 0 ]; then break; fi
        dd if=/dev/zero bs=65536 count=2 2>/dev/null >&6
        sleep .5
    done
    snapshot
    grep -o '"session":{[^}]*}' /tmp/http
    grep -q '"enabled":true,"ready":true' /tmp/http
    test "$(value identified)" -ge 1
    test "$(value tracked)" -ge 1
    test "$candidate" = 1
    test "$(value reports)" -ge 2
    test "$(value estimated_seconds)" -ge 10
    test "$(value charged_seconds)" = "$(value used)"
    test "$(value used)" -gt 0
    test "$(value used)" -le "$(($(date +%s) - start + 1))"
    if [ "$STEWARD_LOCAL_SESSION" = compare ]; then
        test -z "$(value reason)"
        echo 'PASS session comparison is visible without additional billing'
        call POST /api/quotas/rest "{\"id\":\"$policy\"}"
    else
        test "$(value used)" = 10
        test "$(value estimated_today)" = 10
        test "$(value reason)" = rest
        echo 'PASS local session engine reached the limit without a manual rule change'
    fi
}
