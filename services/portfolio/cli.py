"""Depot watch on the command line (#53): credentials, login, status, a test fetch.

  python cli.py credentials   ask for phone number and PIN, write the credentials file (0600)
  python cli.py login         Trade Republic sends a code to the app; type it here
  python cli.py status        ready / needs_login / backoff, without sending a code
  python cli.py fetch [--show]  fetch the holdings once; counts only unless --show
  python cli.py push          fetch and send the snapshot to the server (or only the login status
                              when there is no session); run by portfolio-push.timer
  python cli.py watch         resident (portfolio-watch.service): asks the server every few seconds
                              for a login requested through the assistant and completes it with the
                              code the user gave the assistant; resumes the session every
                              KEEPALIVE seconds and reports a lost session at once

STATE_DIR (default /opt/portfolio/state), TR_CREDENTIALS (default /etc/portfolio/tr.json) and
PUSH_CONFIG (default /etc/portfolio/push.json: {"url": "https://…/portfolio/snapshot", "token": "…"};
the login requests come from the same server's /portfolio/login).
Every use of the session holds an exclusive lock (state/session.lock), so the timer's push and the
watch never resume or log in at the same time. state/session.log records each resume, loss and
login (one JSON line each): how long Trade Republic keeps a web session.
On the Pi as the service user: sudo -u portfolio /opt/portfolio/venv/bin/python /opt/portfolio/cli.py …
"""

import asyncio
import contextlib
import getpass
import json
import logging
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
POLL_IDLE = 20  # seconds between asking the server while nothing is going on
POLL_CODE = 3  # while a login waits for the code
KEEPALIVE = 2 * 3600

log = logging.getLogger("portfolio.cli")

try:
    import fcntl
except ImportError:  # Windows (tests): no lock needed
    fcntl = None


@contextlib.contextmanager
def session_lock():
    STATE_DIR.mkdir(parents=True, exist_ok=True)
    with open(STATE_DIR / "session.lock", "a") as f:
        if fcntl:
            fcntl.flock(f, fcntl.LOCK_EX)
        try:
            yield
        finally:
            if fcntl:
                fcntl.flock(f, fcntl.LOCK_UN)


def note_session(event, **extra):
    """One line in state/session.log: resumed, lost, logged_in (the session lifetime experiment)."""
    line = json.dumps({"at": time.strftime("%Y-%m-%dT%H:%M:%S%z"), "event": event, **extra})
    fd = os.open(STATE_DIR / "session.log", os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o600)
    with os.fdopen(fd, "a", encoding="utf-8") as f:
        f.write(line + "\n")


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


def _config():
    return json.loads(PUSH_CONFIG.read_text(encoding="utf-8"))


def send(body):
    cfg = _config()
    req = urllib.request.Request(cfg["url"], data=json.dumps(body).encode(), method="POST", headers={
        "Authorization": f"Bearer {cfg['token']}", "Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=60) as r:
        return json.loads(r.read() or b"{}")


def ask_server():
    """The server's pending login request: {"request": None | "start" | "code", "code"?}."""
    cfg = _config()
    url = cfg["url"].rsplit("/", 1)[0] + "/login"
    req = urllib.request.Request(url, headers={"Authorization": f"Bearer {cfg['token']}"})
    with urllib.request.urlopen(req, timeout=20) as r:
        return json.loads(r.read() or b"{}")


def _now():
    return time.strftime("%Y-%m-%dT%H:%M:%S%z")


def _connect(src):
    """connect() with the session log: a loss is noted once, from a session that was ready."""
    was = src.state.get("status")
    status = src.connect()
    if status == tr_source.READY:
        note_session("resumed")
    elif was == tr_source.READY:
        note_session("lost")
    return status


def push_with(src):
    """Fetch and send; without a session send only the status, so the server can say so."""
    try:
        status = _connect(src)
    except tr_source.BackoffError as e:
        return send({"tr_status": "backoff", "at": _now(), "detail": str(e)})
    if status != tr_source.READY:
        return send({"tr_status": "needs_login", "at": _now()})
    try:
        snap = snapshot.make(asyncio.run(src.fetch_holdings()))
    except (tr_source.LoginError, TimeoutError) as e:
        send({"tr_status": "error", "at": _now(), "detail": f"{type(e).__name__}: {e}"})
        raise
    return send({"tr_status": "ready", "at": _now(), "snapshot": snap})


def push():
    with session_lock():
        print(push_with(source()))


class Watch:
    """The resident loop of `watch`, one step at a time (tests drive step() with fakes)."""

    def __init__(self, make_source=source, ask=ask_server, report=send, clock=time.time):
        self.make_source, self.ask, self.report, self.clock = make_source, ask, report, clock
        self.login = None  # the TRSource of a running login, and the session lock it holds
        self.lock = None
        self.next_keepalive = clock() + KEEPALIVE

    def _status(self, status, detail=None):
        body = {"tr_status": status, "at": _now()}
        if detail:
            body["detail"] = detail
        self.report(body)

    def _end_login(self):
        self.login = None
        if self.lock:
            self.lock.__exit__(None, None, None)
            self.lock = None

    def step(self):
        """One round. Returns the seconds to sleep."""
        req = self.ask() or {}
        if self.login is not None and self.login.status() != tr_source.NEEDS_CODE:
            log.info("the code expired")
            self._end_login()
            self._status("needs_login", "the code expired")
        if req.get("request") == "start":
            self._start()
        elif req.get("request") == "code":
            self._code(req.get("code", ""))
        elif self.login is None and self.clock() >= self.next_keepalive:
            self.next_keepalive = self.clock() + KEEPALIVE
            with session_lock():
                src = self.make_source()
                was = src.state.get("status")
                try:
                    status = _connect(src)
                except tr_source.BackoffError:
                    status = tr_source.BACKOFF
                if was == tr_source.READY and status == tr_source.NEEDS_LOGIN:
                    self._status("needs_login", "the session expired")
        return POLL_CODE if self.login is not None else POLL_IDLE

    def _start(self):
        if self.login is not None:
            self._status("needs_code", "a code was sent already")
            return
        lock = session_lock()
        lock.__enter__()
        try:
            src = self.make_source()
            countdown = src.start_login()
        except Exception as e:  # noqa: BLE001 - also the browser's errors; the lock must go
            lock.__exit__(None, None, None)
            status = "backoff" if isinstance(e, tr_source.BackoffError) else "error"
            self._status(status, str(e) if isinstance(e, tr_source.LoginError | tr_source.BackoffError) else type(e).__name__)
            return
        if countdown == 0:  # the saved session was still good
            try:
                push_with(src)
            finally:
                lock.__exit__(None, None, None)
            return
        self.login, self.lock = src, lock
        note_session("code_sent")
        self._status("needs_code", f"code sent to the app, valid {countdown} s")

    def _code(self, code):
        if self.login is None:
            self._status("needs_login", "no login was waiting for the code")
            return
        try:
            self.login.submit_code(code)
        except tr_source.LoginError as e:
            if self.login.status() == tr_source.NEEDS_CODE:
                self._status("needs_code", str(e))
            else:
                self._end_login()
                self._status("needs_login", str(e))
            return
        src = self.login
        note_session("logged_in")
        try:
            push_with(src)
        finally:
            self._end_login()


def watch():
    logging.basicConfig(level=logging.INFO, format="%(levelname)s %(message)s")
    w = Watch()
    while True:
        try:
            wait = w.step()
        except Exception as e:  # noqa: BLE001 - the watch must survive the network and the server
            log.warning("round failed: %s", type(e).__name__)
            wait = POLL_IDLE
        time.sleep(wait)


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
        elif cmd == "watch":
            watch()
        else:
            sys.exit(__doc__)
    except (tr_source.LoginError, tr_source.BackoffError, PermissionError, TimeoutError) as e:
        sys.exit(f"{type(e).__name__}: {e}")


if __name__ == "__main__":
    main(sys.argv[1:])
