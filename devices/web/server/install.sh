#!/bin/sh
# Install or update the assistant's page on a server (Debian or Ubuntu with systemd and nginx).
#
#   devices/web/server/install.sh [--secrets] [--site]
#
#   (nothing)   builds core/ and installs it with the page; the old version comes back if the new
#               one does not start
#   --secrets   also the keys (local/secrets.json, only those named below) and the way home
#   --site      also the certificate and nginx' site
# The first time: both. The server's user must be root or may use sudo without a password.
#
# Reads local/web/web.env (git-ignored; the household's values):
#   DOMAIN=assistant.example.org   the page's name, its DNS entry pointing to the server
#   SERVER_SSH=vps                 ssh alias
#   PORT=8140                      the gateway's port on the server's own address
#   DEVICE=web                     its client certificate (services/home-gateway/make_certs.sh), on
#                                  DEVICES of the home gateway; '' = no way home
# and local/home-gateway/gateway.env (VPS_HOST, PORT of the home gateway).
# Environment: SSH (the ssh program, e.g. Windows' own with the keys of its agent), SKIP_DIRTY=1 installs
# a tree with changes that are not committed.
set -e
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../../.." && pwd)
secrets='' site=''
for a in "$@"; do
    case $a in
    --secrets) secrets=1 ;;
    --site) site=1 ;;
    *) echo "unknown: $a" >&2; exit 2 ;;
    esac
done
. "$repo/local/web/web.env"
: "${DOMAIN:?}" "${SERVER_SSH:?}" "${PORT:=8140}"
ssh=${SSH:-ssh}
win() { cygpath -w "$1" 2>/dev/null || echo "$1"; } # for Windows programs in Git Bash
# run: a script from standard input, as root on the server
run() { "$ssh" -o BatchMode=yes "$SERVER_SSH" 'if [ "$(id -u)" = 0 ]; then exec sh -s; else exec sudo sh -s; fi'; }

commit=$(git -C "$repo" rev-parse --short=12 HEAD)
if [ -n "$(git -C "$repo" status --porcelain -- core devices/web devices/android/shared shared)" ]; then
    if [ -z "$SKIP_DIRTY" ]; then
        echo "changes that are not committed: the server would run what the repository does not have" >&2
        exit 1
    fi
    commit=$commit-dirty
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "building $commit"
out=$tmp/files/$commit
mkdir -p "$out" "$tmp/files/etc"
(cd "$repo/core" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
    -ldflags="-s -w -X main.version=$commit -X main.commit=$commit" -o "$(win "$out")/" ./cmd/assistant ./cmd/webgate)
cp -R "$repo/devices/web/static" "$out/static"
cp -R "$repo/devices/android/shared/src/main/assets" "$out/hud"
for f in assistant-gate.service assistant-web.service nginx.conf.tmpl; do
    sed -e "s/@DOMAIN@/$DOMAIN/g" -e "s/@PORT@/$PORT/g" -e 's/\r$//' "$here/$f" > "$tmp/files/etc/$f"
done
cat > "$tmp/files/etc/settings.json" <<EOF
{"state_dir": "/var/lib/assistant-web", "run_dir": "/run/assistant-web", "room": "Browser", "name": "Browser",
 "volume": 100, "memory_limit_mb": 300, "echo_gate": false, "no_lead": true, "primary": false, "wake_word": false}
EOF

if [ -n "$secrets" ]; then
    endpoints=''
    if [ -n "$DEVICE" ]; then
        home=$repo/local/home-gateway
        endpoints=$(. "$home/gateway.env" && echo "$VPS_HOST:$PORT")
        mkdir -p "$tmp/files/etc/home"
        cp "$home/ca.crt" "$tmp/files/etc/home/ca.crt"
        cp "$home/clients/$DEVICE.crt" "$tmp/files/etc/home/client.crt"
        cp "$home/clients/$DEVICE.key" "$tmp/files/etc/home/client.key"
    fi
    python -I "$(win "$here/server_secrets.py")" "$(win "$repo/local/secrets.json")" "$(win "$tmp/files/etc/secrets.json")" "$endpoints"
fi

# The files go through the connection into a directory only root can read.
tar -C "$tmp/files" -cf - . | "$ssh" -o BatchMode=yes "$SERVER_SSH" \
    'if [ "$(id -u)" = 0 ]; then s=; else s=sudo; fi; $s rm -rf /root/assistant-web-new && $s mkdir -m 700 /root/assistant-web-new && $s tar -C /root/assistant-web-new --no-same-owner -xf -'

{ echo "commit=$commit domain=$DOMAIN port=$PORT site=$site"; tr -d '\r' < "$here/remote.sh"; } | run
