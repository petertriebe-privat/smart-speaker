"""Trade Republic, read only: pytr behind an allowlist, the login as a state machine, the holdings.

Trade Republic has no official API and no read-only login: a web session may trade and pay out.
Read only is enforced here, at the three places a request of pytr can leave the process:

- the HTTP session (`requests.Session.request` of the api object): login, session refresh and two
  account reads, by method and path, on api.traderepublic.com only;
- the websocket (`send`): `connect`, `unsub` and `sub` of the topics in READ_TOPICS;
- pytr's direct `requests` calls (payout, cost transparency): refused altogether.

Everything else raises PermissionError before anything is sent, whatever a caller (or a model)
asks for. test_tr_source.py lists every method of pytr's api: a pytr update with a new method
fails the test until the method is classified.

The login (#53): Trade Republic sends a code to the user's app; the code comes back through
submit_code. The session cookies live in the state dir (0600) and are resumed as long as Trade
Republic allows; nothing here keeps a session alive on its own. HTTP 429 sets a back-off that
survives a restart.
"""

import asyncio
import json
import logging
import os
import re
import time
import types
from dataclasses import dataclass
from pathlib import Path
from urllib.parse import urlsplit

import pytr.api as trapi
import requests

log = logging.getLogger("portfolio.tr")

HOST = "api.traderepublic.com"

# Websocket topics that only read. Orders, savings plans, price alarms, watchlist and news
# subscriptions, payouts and every topic not named here are refused.
READ_TOPICS = frozenset({
    "compactPortfolioByType",  # positions: ISIN, quantity, average buy-in
    "accountPairs",            # the securities account number (compactPortfolioByType needs it)
    "cash",                    # the cash account
    "availableCashForPayout",
    "portfolioStatus",
    "instrument",              # name, type, exchanges of one ISIN
    "ticker",                  # the price of one ISIN on one exchange
})

_ID = r"[0-9A-Za-z-]+"
# HTTP requests: (method, path). Login (v1 code, v2 app confirmation), session refresh, two reads.
HTTP_ALLOWED = tuple((m, re.compile(p)) for m, p in (
    ("POST", r"/api/v1/auth/web/login"),
    ("POST", rf"/api/v1/auth/web/login/{_ID}/resend"),
    ("POST", rf"/api/v1/auth/web/login/{_ID}/\d{{4,8}}"),
    ("POST", r"/api/v2/auth/web/login"),
    ("GET", rf"/api/v2/auth/web/login/processes/{_ID}"),
    ("POST", rf"/api/v2/auth/web/login/processes/{_ID}/authenticator-verification"),
    ("GET", r"/api/v1/auth/web/session"),
    ("GET", r"/api/v2/auth/account"),
    ("GET", r"/api/v1/customer/relationships/detailed"),
))


def check_http(method, url):
    """Raise PermissionError unless the request is on the allowlist."""
    parts = urlsplit(url)
    path = parts.path.rstrip("/") or "/"
    if parts.scheme == "https" and parts.hostname == HOST and not parts.query:
        for m, pattern in HTTP_ALLOWED:
            if method.upper() == m and pattern.fullmatch(path):
                return
    raise PermissionError(f"read only: {method.upper()} {parts.hostname}{_redact(path)} refused")


def check_ws(message):
    """Raise PermissionError unless the websocket message only reads."""
    if not isinstance(message, str):
        raise PermissionError("read only: binary websocket message refused")
    verb, _, rest = message.partition(" ")
    if verb == "connect":
        return
    if verb == "unsub" and rest.isdigit():
        return
    if verb == "sub":
        sid, _, payload = rest.partition(" ")
        try:
            topic = json.loads(payload).get("type")
        except (ValueError, AttributeError):
            topic = None
        if sid.isdigit() and topic in READ_TOPICS:
            return
        raise PermissionError(f"read only: topic {topic!r} refused")
    raise PermissionError(f"read only: websocket {verb!r} refused")


def _redact(path):
    # Login paths carry the process id and the code: neither goes into a message or a log.
    return re.sub(r"/\d{4,8}$", "/<code>", re.sub(r"/[0-9a-f]{8}-[0-9a-f-]{27,}", "/<id>", path))


def _refused(*_args, **_kwargs):
    raise PermissionError("read only: direct request of pytr refused")


# pytr calls `requests.request` directly for payout, confirm_payout and the cost transparency
# reads; its own session and exception classes stay usable.
trapi.requests = types.SimpleNamespace(
    Session=requests.Session, exceptions=requests.exceptions,
    request=_refused, get=_refused, post=_refused, put=_refused, delete=_refused,
)


class GuardedSocket:
    """The websocket with every outgoing message checked."""

    def __init__(self, ws):
        self._ws = ws

    async def send(self, message):
        check_ws(message)
        await self._ws.send(message)

    def __getattr__(self, name):
        return getattr(self._ws, name)


class ReadOnlyApi(trapi.TradeRepublicApi):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        # Every HTTP request of pytr goes through its session's request(); tests swap _send_http.
        self._send_http = self._websession.request
        self._websession.request = self._guarded_request

    def _guarded_request(self, method, url, *args, **kwargs):
        check_http(method, url)
        return self._send_http(method, url, *args, **kwargs)

    async def _get_ws(self):
        ws = await super()._get_ws()
        if not isinstance(ws, GuardedSocket):
            ws = self._ws = GuardedSocket(ws)
        return ws

    async def subscribe(self, payload):
        # The socket checks too; failing here keeps the refused topic out of self.subscriptions.
        if payload.get("type") not in READ_TOPICS:
            raise PermissionError(f"read only: topic {payload.get('type')!r} refused")
        return await super().subscribe(payload)

    def switch_account(self, *_args, **_kwargs):
        _refused()  # only the login's own account; POST /api/v2/auth/web/session is not allowed anyway

    def payout(self, *_args, **_kwargs):
        _refused()

    def confirm_payout(self, *_args, **_kwargs):
        _refused()

    def order_cost(self, *_args, **_kwargs):
        _refused()

    def savings_plan_cost(self, *_args, **_kwargs):
        _refused()


@dataclass
class Credentials:
    phone: str
    pin: str

    def __repr__(self):
        return f"Credentials(phone='{self.phone[:5]}…', pin='****')"


def load_credentials(path):
    """{"phone": "+49…", "pin": "…"}: a file (in /run/secrets), not the environment."""
    data = json.loads(Path(path).read_text(encoding="utf-8"))
    return Credentials(phone=str(data["phone"]).strip(), pin=str(data["pin"]).strip())


class BackoffError(RuntimeError):
    pass


class LoginError(RuntimeError):
    pass


# Statuses: ready (a session), needs_login (none; start_login sends a code to the app),
# needs_code (waiting for the code), backoff (Trade Republic said 429: nothing is sent until then).
READY, NEEDS_LOGIN, NEEDS_CODE, BACKOFF = "ready", "needs_login", "needs_code", "backoff"

BACKOFF_SECONDS = 3 * 3600  # after a 429 without Retry-After
FRESH_SECONDS = 240  # pytr refreshes the session after 290 s
# How long a started login waits for the code. Trade Republic's countdownInSeconds (~30 s) is only
# the wait before the code may be sent again by SMS; a code relayed through the assistant takes longer.
CODE_WINDOW = 300
CODE_RE = re.compile(r"\d{4}")


class TRSource:
    def __init__(self, state_dir, credentials, waf="playwright", transport=None, clock=time.time):
        self.dir = Path(state_dir)
        self.dir.mkdir(parents=True, exist_ok=True)
        self.cookies = self.dir / "tr_cookies.txt"
        self.state_file = self.dir / "tr_state.json"
        self.creds = credentials
        self.waf = waf
        self.transport = transport  # tests: a fake for the HTTP requests
        self.clock = clock
        self.api = None
        self.state = self._load_state()
        self.countdown_until = 0.0  # in memory: a code is only good for the running login
        self.checked_at = 0.0  # when Trade Republic last accepted the session

    # --- state ---

    def _load_state(self):
        try:
            return json.loads(self.state_file.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return {}

    def _save_state(self):
        tmp = self.state_file.with_suffix(".tmp")
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(self.state, f)
        os.replace(tmp, self.state_file)

    def status(self):
        if self.clock() < self.state.get("backoff_until", 0):
            return BACKOFF
        if self.api is not None and self.state.get("status") == READY:
            return READY
        if self.state.get("status") == NEEDS_CODE and self.clock() < self.countdown_until:
            return NEEDS_CODE
        return NEEDS_LOGIN

    def _set(self, status, **extra):
        self.state.update(status=status, **extra)
        self._save_state()

    def _new_api(self):
        api = ReadOnlyApi(phone_no=self.creds.phone, pin=self.creds.pin, save_cookies=True,
                          cookies_file=self.cookies, waf_token=self.waf)
        if self.transport is not None:
            api._send_http = self.transport
        return api

    def _save_cookies(self):
        self.api.save_websession()
        try:
            os.chmod(self.cookies, 0o600)
        except OSError:
            pass

    def _guard_backoff(self):
        until = self.state.get("backoff_until", 0)
        if self.clock() < until:
            raise BackoffError(f"Trade Republic asked to wait (HTTP 429) until {time.strftime('%H:%M', time.localtime(until))}")

    def _note_http_error(self, err):
        """A 429 starts the back-off; 401 means the session is gone."""
        r = getattr(err, "response", None)
        code = getattr(r, "status_code", None)
        if code == 429:
            try:
                wait = max(int(r.headers.get("Retry-After", "")), 600)
            except (TypeError, ValueError):
                wait = BACKOFF_SECONDS
            self.api = None
            self._set(NEEDS_LOGIN, backoff_until=self.clock() + wait)
            log.warning("Trade Republic answered 429: no request for %d min", wait // 60)
            raise BackoffError("Trade Republic asked to wait (HTTP 429)") from None
        if code in (401, 403):
            self.api = None
            self._set(NEEDS_LOGIN)
            log.info("session gone (HTTP %s)", code)
        return code

    # --- login ---

    def connect(self):
        """Resume the saved session if Trade Republic still accepts it. Sends no code.

        A session checked within FRESH_SECONDS is used as it is; an older one is resumed again
        (fetches are rare, and a stale api would only fail halfway through)."""
        self._guard_backoff()
        if self.status() == READY and self.clock() - self.checked_at < FRESH_SECONDS:
            return READY
        self.api = None
        if not self.cookies.exists():
            self._set(NEEDS_LOGIN)
            return NEEDS_LOGIN
        api = self._new_api()
        try:
            ok = api.resume_websession()
        except requests.exceptions.HTTPError as e:
            self._note_http_error(e)
            ok = False
        if not ok:
            self.cookies.unlink(missing_ok=True)
            self._set(NEEDS_LOGIN)
            return NEEDS_LOGIN
        self.api = api
        self.checked_at = self.clock()
        self._save_cookies()
        self._set(READY, resumed_at=self.clock())
        log.info("session resumed")
        return READY

    def start_login(self):
        """Start a login: Trade Republic sends a code to the user's app. Returns the seconds the login
        waits for the code (CODE_WINDOW at least). A login still running is reused instead of sending
        a second code."""
        self._guard_backoff()
        if self.status() == NEEDS_CODE:
            return int(self.countdown_until - self.clock())
        if self.connect() == READY:
            return 0
        api = self._new_api()
        try:
            countdown = api.initiate_weblogin()
        except requests.exceptions.HTTPError as e:
            self._note_http_error(e)
            raise LoginError(f"login refused (HTTP {getattr(e.response, 'status_code', '?')})") from None
        except ValueError as e:  # pytr: WAF block, errors in the answer
            raise LoginError(str(e)) from None
        self.api = api
        window = max(countdown, CODE_WINDOW)
        self.countdown_until = self.clock() + window
        self._set(NEEDS_CODE, login_started=self.clock())
        log.info("login started, waiting %ds for the code", window)
        return window

    def submit_code(self, code):
        """Complete the login with the code from the app."""
        code = str(code).strip().replace(" ", "")
        if self.status() != NEEDS_CODE:
            raise LoginError("no login is waiting for a code; start one first")
        if not CODE_RE.fullmatch(code):
            raise LoginError("the code has four digits")
        try:
            self.api.complete_weblogin(code)
        except requests.exceptions.HTTPError as e:
            # A wrong code keeps the login: the user may try again while the code is valid.
            status = getattr(e.response, "status_code", None)
            if status == 429:
                self._note_http_error(e)
            if status in (400, 401, 403):
                raise LoginError("Trade Republic did not accept the code") from None
            raise LoginError(f"login failed (HTTP {status})") from None
        self.countdown_until = 0.0
        self.checked_at = self.clock()
        self._save_cookies()
        self._set(READY, logged_in_at=self.clock())
        log.info("logged in")
        return READY

    # --- reading ---

    async def fetch_holdings(self, timeout=15.0):
        """Positions with name, type, exchanges and Trade Republic's price, and the cash account.

        {"positions": [{"isin", "quantity", "average_buy_in", "name", "type", "exchanges",
        "price", "price_time"}], "cash": [{"amount", "currency"}], "fetched_at"}; amounts as
        strings, as Trade Republic sends them.
        """
        self._guard_backoff()
        if self.connect() != READY:
            raise LoginError("no session: start a login")
        tr = self.api
        try:
            raw = await _collect(tr, [tr.compact_portfolio(), tr.cash()], timeout)
            positions = []
            for cat in raw.get("compactPortfolioByType", {}).get("categories", []):
                for p in cat.get("positions", []):
                    isin = p.get("isin") or p.get("instrumentId")
                    if isin:
                        positions.append({"isin": isin, "quantity": str(p.get("netSize", "0")),
                                          "average_buy_in": str(p.get("averageBuyIn", "0"))})
            details = await _collect_each(tr, positions, lambda p: tr.instrument_details(p["isin"]), timeout)
            for p, d in zip(positions, details, strict=True):
                d = d or {}
                p["name"] = d.get("shortName") or d.get("name") or p["isin"]
                p["type"] = d.get("typeId", "")
                p["exchanges"] = list(d.get("exchangeIds") or [])
            tickers = await _collect_each(
                tr, positions,
                lambda p: tr.ticker(p["isin"], exchange=p["exchanges"][0]) if p["exchanges"] else None,
                timeout)
            for p, t in zip(positions, tickers, strict=True):
                last = (t or {}).get("last") or {}
                p["price"] = str(last["price"]) if "price" in last else None
                p["price_time"] = last.get("time")
            cash = raw.get("cash") or []
            cash = cash if isinstance(cash, list) else [cash]
        except requests.exceptions.HTTPError as e:
            self._note_http_error(e)
            raise LoginError("Trade Republic refused the request") from None
        except trapi.TradeRepublicError as e:
            # A websocket error (an expired session among them): the next fetch resumes afresh.
            self.api = None
            raise LoginError(f"Trade Republic refused {e.subscription.get('type')}: {_error_code(e)}") from None
        finally:
            await tr.close()
        self._save_cookies()
        return {
            "positions": positions,
            "cash": [{"amount": str(c.get("amount")), "currency": c.get("currencyId", "EUR")} for c in cash],
            "fetched_at": self.clock(),
        }


def _error_code(err):
    try:
        return err.error["errors"][0]["errorCode"]
    except (KeyError, IndexError, TypeError):
        return "unknown error"


async def _collect(tr, subscribes, timeout):
    """Subscribe, wait for one answer per topic, unsubscribe. Returns {topic: answer}."""
    pending = {}
    for coro in subscribes:
        sid = await coro
        pending[sid] = tr.subscriptions[sid]["type"]
    out = {}
    deadline = time.monotonic() + timeout
    while pending:
        left = deadline - time.monotonic()
        if left <= 0:
            raise TimeoutError(f"no answer for {sorted(pending.values())}")
        sid, sub, answer = await asyncio.wait_for(tr.recv(), left)
        if sid in pending:
            out[pending.pop(sid)] = answer
            await tr.unsubscribe(sid)
    return out


async def _collect_each(tr, items, subscribe, timeout):
    """One subscription per item (None: skipped); answers in the items' order, None where missing."""
    by_sid = {}
    for i, item in enumerate(items):
        coro = subscribe(item)
        if coro is not None:
            by_sid[await coro] = i
    out = [None] * len(items)
    deadline = time.monotonic() + timeout
    while by_sid:
        left = deadline - time.monotonic()
        if left <= 0:
            log.warning("%d answers missing", len(by_sid))
            break
        try:
            sid, sub, answer = await asyncio.wait_for(tr.recv(), left)
        except asyncio.TimeoutError:
            log.warning("%d answers missing", len(by_sid))
            break
        except trapi.TradeRepublicError as e:  # one instrument without a price: keep the rest
            by_sid.pop(e.subscription_id, None)
            continue
        if sid in by_sid:
            out[by_sid.pop(sid)] = answer
            await tr.unsubscribe(sid)
    for sid in by_sid:
        await tr.unsubscribe(sid)
    return out
