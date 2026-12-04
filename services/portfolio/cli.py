"""Depot watch on the command line (#53): credentials, login, status, a test fetch.

  python cli.py credentials   ask for phone number and PIN, write the credentials file (0600)
  python cli.py login         Trade Republic sends a code to the app; type it here
  python cli.py status        ready / needs_login / backoff, without sending a code
  python cli.py fetch [--show]  fetch the holdings once; counts only unless --show
  python cli.py push          fetch and send the snapshot to the server (or only the login status
                              when there is no session); run by portfolio-push.timer

STATE_DIR (default /opt/portfolio/state), TR_CREDENTIALS (default /etc/portfolio/tr.json) and
PUSH_CONFIG (default /etc/portfolio/push.json: {"url": "https://…/portfolio/snapshot", "token": "…"}).
On the Pi as the service user: sudo -u portfolio /opt/portfolio/venv/bin/python /opt/portfolio/cli.py …
"""

import asyncio
import getpass
import json
import os
import sys
import time
import urllib.request
from decimal import Decimal
from pathlib import Path

import snapshot
import tr_source

STATE_DIR = Path(os.environ.get("STATE_DIR", "/opt/portfolio/state"))
CREDENTIALS = Path(os.environ.get("TR_CREDENTIALS", "/etc/portfolio/tr.json"))
PUSH_CONFIG = Path(os.environ.get("PUSH_CONFIG", "/etc/portfolio/push.json"))


def source():
    return tr_source.TRSource(STATE_DIR, tr_source.load_credentials(CREDENTIALS))


def credentials():
    phone = input("Phone number (+49…): ").strip()
    pin = getpass.getpass("PIN (hidden): ").strip()
    if not phone.startswith("+") or not pin.isdigit():
        sys.exit("phone number with country code (+49…), PIN digits only")
    CREDENTIALS.parent.mkdir(parents=True, exist_ok=True)
    fd = os.open(CREDENTIALS, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        json.dump({"phone": phone, "pin": pin}, f)
    print(f"written: {CREDENTIALS}")


def login():
    src = source()
    countdown = src.start_login()
    if countdown == 0:
        print("session resumed, no code needed")
        return
    code = input(f"Code from the Trade Republic app ({countdown} s): ")
    src.submit_code(code)
    print("logged in")


def status():
    src = source()
    print(src.connect())


def fetch(show):
    holdings = asyncio.run(source().fetch_holdings())
    positions = holdings["positions"]
    priced = [p for p in positions if p["price"] is not None]
    print(f"{len(positions)} positions, {len(priced)} with a price, cash accounts: {len(holdings['cash'])}")
    if not show:
        return
    total = Decimal(0)
    for p in sorted(priced, key=lambda p: -Decimal(p["price"]) * Decimal(p["quantity"])):
        value = Decimal(p["price"]) * Decimal(p["quantity"])
        total += value
        print(f"{p['name'][:30]:30} {p['isin']:13} {p['type']:8} {Decimal(p['quantity']):>12.4f} {value:>11.2f}")
    print(f"depot {total:.2f}, cash " + ", ".join(f"{c['amount']} {c['currency']}" for c in holdings["cash"]))


def send(body):
    cfg = json.loads(PUSH_CONFIG.read_text(encoding="utf-8"))
    req = urllib.request.Request(cfg["url"], data=json.dumps(body).encode(), method="POST", headers={
        "Authorization": f"Bearer {cfg['token']}", "Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=60) as r:
        return json.loads(r.read() or b"{}")


def push():
    """Fetch and send; without a session send only the status, so the server can say so."""
    at = time.strftime("%Y-%m-%dT%H:%M:%S%z")
    src = source()
    try:
        status = src.connect()
    except tr_source.BackoffError as e:
        print(send({"tr_status": "backoff", "at": at, "detail": str(e)}))
        return
    if status != tr_source.READY:
        print(send({"tr_status": "needs_login", "at": at}))
        return
    try:
        snap = snapshot.make(asyncio.run(src.fetch_holdings()))
    except (tr_source.LoginError, TimeoutError) as e:
        print(send({"tr_status": "error", "at": at, "detail": f"{type(e).__name__}: {e}"}))
        raise
    print(send({"tr_status": "ready", "at": at, "snapshot": snap}))


def main(args):
    cmd = args[0] if args else ""
    try:
        if cmd == "credentials":
            credentials()
        elif cmd == "login":
            login()
        elif cmd == "status":
            status()
        elif cmd == "fetch":
            fetch("--show" in args)
        elif cmd == "push":
            push()
        else:
            sys.exit(__doc__)
    except (tr_source.LoginError, tr_source.BackoffError, PermissionError, TimeoutError) as e:
        sys.exit(f"{type(e).__name__}: {e}")


if __name__ == "__main__":
    main(sys.argv[1:])
