#!/bin/sh
# Run on the server as root: install.sh <interface>
set -eu
interface="${1:?usage: install.sh <interface>}"
here="$(cd "$(dirname "$0")" && pwd)"
[ -e "/sys/class/net/$interface" ] || { echo "no interface $interface" >&2; exit 1; }
install -m 0755 "$here/net-watch" /usr/local/sbin/net-watch
install -m 0644 "$here/systemd/net-watch.service" "$here/systemd/net-watch.timer" /etc/systemd/system/
echo "NET_WATCH_INTERFACE=$interface" > /etc/default/net-watch
systemctl daemon-reload
systemctl enable --now net-watch.timer
systemctl start net-watch.service
