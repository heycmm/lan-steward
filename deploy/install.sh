#!/bin/sh
# One-time installation on a dedicated Debian 12+ VM with systemd.
set -eu
umask 077
export LC_ALL=C PATH=/usr/sbin:/usr/bin:/sbin:/bin
app=/opt/lan-steward
units=/etc/systemd/system
service=lan-steward.service
gateway=lan-steward-gateway.service
assets=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
fail() { printf '%s\n' "$*" >&2; exit 1; }

[ "$#" = 2 ] || fail "Usage: $0 ./lan-steward ./config.json"
[ "$(id -u)" = 0 ] && [ -d /run/systemd/system ] || fail "Run as root on a dedicated systemd VM"
[ -f "$1" ] && [ -f "$2" ] || fail "Provide the Linux binary and configuration"
for cmd in systemctl ip ss nft ping awk flock install cmp getent useradd userdel runuser; do
    command -v "$cmd" >/dev/null || fail "Missing dependency: $cmd"
done
for asset in "$service" "$gateway" wait-ready; do
    [ -f "$assets/$asset" ] || fail "Missing deploy/$asset"
done
exec 9>/run/lan-steward-install.lock
flock -n 9 || fail "Installation already running"
for path in "$app" "$units/$service" "$units/$gateway" /run/lan-steward-gateway; do
    [ ! -e "$path" ] && [ ! -L "$path" ] || fail "Refusing to overwrite $path"
done
for unit in "$gateway" "$service"; do
    [ "$(systemctl show --value -p LoadState "$unit")" = not-found ] || fail "Already installed: $unit"
done
if getent passwd lan-steward >/dev/null || getent group lan-steward >/dev/null; then
    fail "The lan-steward service identity already exists"
fi
if [ -e /etc/lan-steward.env ] || [ -L /etc/lan-steward.env ]; then
    [ -f /etc/lan-steward.env ] && [ "$(stat -c '%u:%g:%a' /etc/lan-steward.env)" = 0:0:600 ] ||
        fail "Optional /etc/lan-steward.env must be a root-owned regular file with mode 0600"
fi

account=0
registered=0
rollback() {
    trap - 0 HUP INT TERM
    echo "Installation failed, rolling back" >&2
    if [ "$registered" = 1 ]; then
        systemctl disable --now "$gateway"
        systemctl stop "$service"
    fi
    [ ! -e /run/lan-steward-gateway ] || fail "Gateway state remains. Run $app/gateway down before removing the installation"
    rm -f "$units/$gateway" "$units/$service"
    systemctl daemon-reload
    if [ "$account" = 1 ]; then
        userdel lan-steward
    fi
    rm -f "$app/config.json" "$app/.plan" "$app/gateway" "$app/lan-steward" "$app/wait-ready"
    if [ -d "$app/.state" ]; then
        rm -r -- "$app/.state"
    fi
    rmdir "$app"
    exit 1
}

mkdir -m 0755 "$app"
trap rollback 0
trap 'exit 1' HUP INT TERM
useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin lan-steward
account=1
install -o root -g root -m 0755 -- "$1" "$app/lan-steward"
install -o root -g lan-steward -m 0640 -- "$2" "$app/config.json"
install -o root -g root -m 0755 "$assets/wait-ready" "$app/wait-ready"
cd "$app"
# Never give the service account a writable descriptor to the installed executable.
runuser -u lan-steward -- ./lan-steward plan > .plan
sh -n .plan
install -o root -g lan-steward -m 0740 .plan gateway
rm .plan
install -d -o lan-steward -g lan-steward -m 0700 .state
install -m 0644 "$assets/$service" "$assets/$gateway" "$units/"
systemctl daemon-reload
registered=1
systemctl enable --now "$gateway"
systemctl is-active --quiet "$gateway"
systemctl is-active --quiet "$service"
trap - 0 HUP INT TERM
echo "LAN Steward active. Check systemctl status $gateway $service"
