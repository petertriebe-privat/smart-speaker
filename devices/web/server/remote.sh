# The server's half of install.sh, run there as root with commit, domain, port and site set.
# shellcheck shell=sh disable=SC2154
set -e
new=/root/assistant-web-new
app=/opt/assistant-web
trap 'rm -rf "$new"' EXIT

for u in assistant-gate assistant-web; do
    getent passwd $u >/dev/null || useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin $u
done

mkdir -p $app/releases /etc/assistant-web
chmod 755 $app $app/releases
chmod 755 /etc/assistant-web
old=$(readlink $app/current || true)
rm -rf "$app/releases/$commit"
mv "$new/$commit" "$app/releases/$commit"
chown -R root:root "$app/releases/$commit"
chmod -R u=rwX,go=rX "$app/releases/$commit"
chmod 755 "$app/releases/$commit/assistant" "$app/releases/$commit/webgate"

install -m 644 "$new/etc/settings.json" /etc/assistant-web/settings.json
if [ -f "$new/etc/secrets.json" ]; then
    install -m 600 "$new/etc/secrets.json" /etc/assistant-web/secrets.json
fi
if [ -d "$new/etc/home" ]; then
    install -d -m 700 -o assistant-web -g assistant-web /var/lib/assistant-web /var/lib/assistant-web/home
    for f in ca.crt client.crt client.key; do
        install -m 600 -o assistant-web -g assistant-web "$new/etc/home/$f" /var/lib/assistant-web/home/$f
    done
fi
for s in assistant-gate assistant-web; do
    install -m 644 "$new/etc/$s.service" /etc/systemd/system/$s.service
done
systemctl daemon-reload

start() {
    ln -sfn "$1" $app/current
    systemctl enable -q assistant-gate assistant-web
    systemctl restart assistant-gate assistant-web
}
# healthy: both run without a restart for a while, the page answers and the assistant is connected.
healthy() {
    since=$(date '+%Y-%m-%d %H:%M:%S')
    for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
        sleep 2
        if curl -fs -o /dev/null -H "Host: $domain" "http://127.0.0.1:$port/" &&
            journalctl -u assistant-gate --since "$since" -o cat | grep -q 'the assistant is here'; then
            n=$(systemctl show -p NRestarts --value assistant-web)
            sleep 5
            [ "$n" = "$(systemctl show -p NRestarts --value assistant-web)" ] && systemctl is-active -q assistant-web assistant-gate && return 0
        fi
    done
    return 1
}
start "releases/$commit"
if healthy; then
    echo "running: $commit"
else
    echo "the new version does not run:" >&2
    journalctl -u assistant-gate -u assistant-web -n 30 --no-pager -o cat >&2
    if [ -n "$old" ] && [ "$old" != "releases/$commit" ]; then
        start "$old"
        echo "back to $old" >&2
    fi
    exit 1
fi
# the running version and the one before stay
find $app/releases -mindepth 1 -maxdepth 1 -type d ! -name "$commit" ! -name "$(basename "${old:-none}")" -exec rm -rf {} +

if [ -n "$site" ]; then
    conf=/etc/nginx/sites-available/assistant-web
    link=/etc/nginx/sites-enabled/assistant-web
    if [ ! -f "/etc/letsencrypt/live/$domain/fullchain.pem" ]; then
        certbot certonly --nginx -n -d "$domain"
    fi
    if [ -f $conf ]; then cp $conf $conf.bak; fi
    install -m 644 "$new/etc/nginx.conf.tmpl" $conf
    ln -sfn $conf $link
    if nginx -t 2>"$new/nginx-t"; then
        systemctl reload nginx
        rm -f $conf.bak
        echo "nginx: https://$domain"
    else
        cat "$new/nginx-t" >&2
        if [ -f $conf.bak ]; then mv $conf.bak $conf; else rm -f $link $conf; fi
        exit 1
    fi
fi
