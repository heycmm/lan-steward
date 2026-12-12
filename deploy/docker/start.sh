#!/bin/sh
# Launcher for the offline bundle. All arguments are local to the chosen Compose project.
set -eu
cd "$(dirname "$0")"
mode=${1:-review}
[ "$#" -le 1 ] || { echo "Usage: sh start.sh [demo|review|gateway|ebpf]" >&2; exit 2; }
case "$mode" in
    demo|review)
        export STEWARD_MODE="$mode"
        set -- -f compose.yaml
        ;;
    gateway|ebpf)
        [ -f gateway.env ] || { echo "Copy gateway.env.example to gateway.env and configure your LAN first." >&2; exit 2; }
        set -- --env-file gateway.env -f compose.gateway.yaml
        if [ "$mode" = ebpf ]; then set -- "$@" -f compose.ebpf.yaml; fi
        ;;
    *) echo "Usage: sh start.sh [demo|review|gateway|ebpf]" >&2; exit 2 ;;
esac
docker compose "$@" config --quiet
docker image load -i image.tar.gz
docker compose "$@" up --no-build --wait --wait-timeout 100 -d
docker compose "$@" ps
