"""Depot watch on the command line (#53): credentials, login, status, a test fetch.

  python cli.py credentials   ask for phone number and PIN, write the credentials file (0600)
  python cli.py login         Trade Republic sends a code to the app; type it here
  python cli.py status        ready / needs_login / backoff, without sending a code
  python cli.py fetch [--show]  fetch the holdings once; counts only unless --show

STATE_DIR (default /opt/portfolio/state) and TR_CREDENTIALS (default /etc/portfolio/tr.json).
On the Pi as the service user: sudo -u portfolio /opt/portfolio/venv/bin/python /opt/portfolio/cli.py …
"""

import asyncio
import getpass
import json
import os
import sys
from decimal import Decimal
from pathlib import Path

import tr_source

STATE_DIR = Path(os.environ.get("STATE_DIR", "/opt/portfolio/state"))
CREDENTIALS = Path(os.environ.get("TR_CREDENTIALS", "/etc/portfolio/tr.json"))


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
        else:
            sys.exit(__doc__)
    except (tr_source.LoginError, tr_source.BackoffError, PermissionError, TimeoutError) as e:
        sys.exit(f"{type(e).__name__}: {e}")


if __name__ == "__main__":
    main(sys.argv[1:])
