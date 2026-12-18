#!/bin/sh
# Run both no-router modes in fresh, isolated network namespaces.
set -eu
cd "$(dirname "$0")"
image=${1:-lan-steward:local}
for session in compare enforce; do
    STEWARD_LOCAL_SESSION="$session" sh ./inspection.sh "$image"
done
