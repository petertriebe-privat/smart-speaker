#!/bin/sh
# Install or update the depot watch on the Raspberry Pi (run there with sudo from a checkout of
# the repository). See README.md.
#   sudo sh services/portfolio/install.sh
# Creates the user portfolio, /opt/portfolio with the code (copies: a later checkout does not
# change them), a venv with the pinned requirements, the headless Chromium for the login's WAF
# token, the state dir (0700), /etc/portfolio for the credentials file (cli.py credentials) and
# the push to the server (portfolio-push.timer) and the login watch (portfolio-watch.service), both
# enabled once /etc/portfolio/push.json exists.
set -eu
SRC=$(cd "$(dirname "$0")" && pwd)
HOME_DIR=/opt/portfolio
id portfolio >/dev/null 2>&1 || useradd --system --create-home --home-dir "$HOME_DIR" --shell /usr/sbin/nologin portfolio
mkdir -p "$HOME_DIR/state" /etc/portfolio
for f in tr_source.py snapshot.py cli.py requirements.txt; do
    install -m 644 "$SRC/$f" "$HOME_DIR/$f"
done
command -v git >/dev/null || apt-get install -y -qq git >/dev/null
python3 -c 'import venv, ensurepip' 2>/dev/null || apt-get install -y -qq python3-venv >/dev/null
[ -x "$HOME_DIR/venv/bin/python" ] || python3 -m venv "$HOME_DIR/venv"
"$HOME_DIR/venv/bin/pip" install -q --upgrade pip
"$HOME_DIR/venv/bin/pip" install -q -r "$HOME_DIR/requirements.txt"
# Chromium's libraries as root, the browser itself into the service user's home.
"$HOME_DIR/venv/bin/playwright" install-deps chromium >/dev/null 2>&1 ||
    apt-get install -y -qq libnss3 libnspr4 libatk1.0-0t64 libatk-bridge2.0-0t64 libcups2t64 libxkbcommon0 \
        libxcomposite1 libxdamage1 libxfixes3 libxrandr2 libgbm1 libasound2t64 libpango-1.0-0 libcairo2 >/dev/null
# The service may write its state and the browser cache, never its own code or venv: the allowlist
# in tr_source.py is what keeps a session that could trade read only.
mkdir -p "$HOME_DIR/.cache"
chown root:portfolio "$HOME_DIR"
chmod 750 "$HOME_DIR"
chown -R root:root "$HOME_DIR/venv" "$HOME_DIR"/*.py "$HOME_DIR/requirements.txt"
chown -R portfolio:portfolio "$HOME_DIR/state" "$HOME_DIR/.cache"
sudo -u portfolio HOME="$HOME_DIR" "$HOME_DIR/venv/bin/playwright" install --only-shell chromium >/dev/null
chmod 700 "$HOME_DIR/state"
chown portfolio:portfolio /etc/portfolio
chmod 700 /etc/portfolio
for unit in portfolio-push.service portfolio-push.timer portfolio-watch.service; do
    install -m 644 "$SRC/systemd/$unit" "/etc/systemd/system/$unit"
done
systemctl daemon-reload
if [ -f /etc/portfolio/push.json ]; then
    systemctl enable --now portfolio-push.timer >/dev/null
    systemctl enable portfolio-watch.service >/dev/null
    systemctl restart portfolio-watch.service
else
    echo "the push stays off until /etc/portfolio/push.json exists (README.md)"
fi
[ -f /etc/portfolio/tr.json ] ||
    echo "then: sudo -u portfolio $HOME_DIR/venv/bin/python $HOME_DIR/cli.py credentials, then … login (README.md)"
