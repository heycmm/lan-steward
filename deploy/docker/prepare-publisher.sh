#!/bin/sh
# Provision only the selected Linux Docker host. Inputs are files, never key values.
set -eu
umask 077
[ "$#" = 2 ] && [ "$(id -u)" = 0 ] || {
    echo "Usage: sudo sh prepare-publisher.sh /secure/github_token /secure/signing_seed" >&2
    exit 2
}
[ -f "$1" ] && [ -s "$1" ] && [ -f "$2" ] && [ "$(wc -c < "$2")" -eq 32 ] || {
    echo "Expected a token file and the matching 32-byte raw Ed25519 signing seed" >&2
    exit 1
}
dir="$PWD/publisher-secrets"
[ -f "$PWD/compose.yaml" ] || { echo "Run from the deployment directory" >&2; exit 1; }
[ ! -L "$dir" ] && [ ! -e "$dir/github_token" ] && [ ! -e "$dir/signing_seed" ] || {
    echo "Refusing to replace existing publisher secrets" >&2
    exit 1
}
install -d -o 10001 -g 10001 -m 0700 "$dir"
install -o 10001 -g 10001 -m 0400 "$2" "$dir/signing_seed"
install -o 10001 -g 10001 -m 0400 "$1" "$dir/github_token"
echo "Files provisioned. Refresh the Rules update page to check readiness."
