"""The depot watch on the server (#53): receives the Pi's snapshots, values them with public quotes
and offers reading MCP tools. It never sees the Trade Republic session.

  POST /portfolio/snapshot   the Pi's push (bearer PORTFOLIO_PUSH_TOKEN): {"tr_status", "at",
                             "snapshot"?}; the snapshot is validated (snapshot.validate)
  GET /portfolio/login       the Pi asks for a login request (bearer PORTFOLIO_PUSH_TOKEN):
                             {"request": null | "start" | "code", "code"?}; each is handed out once
  /portfolio/mcp             MCP, Streamable HTTP (bearer PORTFOLIO_READ_TOKEN): portfolio_overview,
                             portfolio_positions, portfolio_history, portfolio_login_start,
                             portfolio_login_code, portfolio_analysis, portfolio_projection,
                             portfolio_news, portfolio_assessment

Login through the assistant: the Pi holds the session and cannot be reached from here, so it asks
GET /portfolio/login every few seconds. portfolio_login_start leaves a request there; the Pi starts
the login (Trade Republic sends a code to the user's app) and pushes needs_code; the assistant asks
the user for the code, portfolio_login_code leaves it for the Pi (in memory only, for
CODE_TTL), the Pi completes the login and pushes a fresh snapshot. When the Pi reports a lost
session, a hint goes to the assistant through Home Assistant (notify.py), and so do the rules'
hints on the depot after each quote round (rules.py). After each round research.py goes on with the
market data, the news and the analyst; trouble there never touches the quotes or the rules.

Quotes: every 15 minutes while Lang & Schwarz trades (Mon-Fri 07:30-23:00 Berlin), crypto only
otherwise, with a full refresh every 3 hours. Environment: STATE_DIR (/data), HOST, PORT
(127.0.0.1:8130), the two tokens; the analyst's in analyst.py.
"""

import asyncio
import contextlib
import hmac
import json
import logging
import os
from datetime import datetime, time, timedelta, timezone
from decimal import Decimal
from pathlib import Path
from zoneinfo import ZoneInfo

from mcp.server.fastmcp import FastMCP
from starlette.applications import Starlette
from starlette.middleware.base import BaseHTTPMiddleware
from starlette.requests import Request
from starlette.responses import JSONResponse
from starlette.routing import Mount, Route

import analysis
import analyst
import market
import news
import notify
import quotes as quotes_mod
import research
import rules
import snapshot as snap_mod
import valuation

log = logging.getLogger("portfolio.server")

STATE_DIR = Path(os.environ.get("STATE_DIR", "/data"))
PUSH_TOKEN = os.environ.get("PORTFOLIO_PUSH_TOKEN", "")
READ_TOKEN = os.environ.get("PORTFOLIO_READ_TOKEN", "")
BERLIN = ZoneInfo("Europe/Berlin")
MARKET_OPEN, MARKET_CLOSE = time(7, 30), time(23, 0)
INTERVAL = 15 * 60
FULL_EVERY = timedelta(hours=3)
MAX_BODY = 512 * 1024
TR_STATUSES = {"ready", "needs_login", "needs_code", "backoff", "error"}
REQUEST_TTL = timedelta(minutes=2)  # a login request the Pi has not picked up by then is dropped
CODE_TTL = timedelta(minutes=5)
WAIT_FOR_PI = 25  # seconds a login tool waits for the Pi's answer
LOGIN_HINT = ("The Trade Republic session has expired, so the depot shows the holdings of the last fetch. "
              "Ask the admin whether to log in again. If yes: call depot_portfolio_login_start, ask for the "
              "four-digit code that Trade Republic then sends to the app, pass it to depot_portfolio_login_code.")


def now():
    return datetime.now(timezone.utc)


def market_open(t):
    local = t.astimezone(BERLIN)
    return local.weekday() < 5 and MARKET_OPEN <= local.time() < MARKET_CLOSE


class State:
    """The server's state: snapshots, quotes, the Pi's last word, the daily values."""

    def __init__(self, directory, get_json=quotes_mod.httpx_get_json, clock=now, hints=None,
                 get_text=market.httpx_get_text, openhands=None):
        self.dir = Path(directory)
        self.dir.mkdir(parents=True, exist_ok=True)
        self.store = snap_mod.Store(self.dir / "snapshots")
        self.quotes = quotes_mod.Quotes(self.dir / "quotes", get_json=get_json, now=clock)
        self.clock = clock
        self.pi_file = self.dir / "pi.json"
        self.daily_file = self.dir / "daily.json"
        self.last_full = None
        self.lock = asyncio.Lock()
        self.notifier = notify.Notifier(self.dir / "hints_sent.json", hints, clock)
        self.login = None  # {"request": "start" | "code", "code"?, "until"}: memory only
        self.pi_polled_at = None
        self.research = research.Research(self.dir, get_json, get_text, clock, openhands)

    def pi(self):
        try:
            return json.loads(self.pi_file.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return {}

    async def receive(self, body):
        """The Pi's push. Returns a short answer; raises SnapshotError on a bad snapshot."""
        status = body.get("tr_status")
        if status not in TR_STATUSES:
            raise snap_mod.SnapshotError("unknown tr_status")
        saved = None
        if body.get("snapshot") is not None:
            saved = self.store.save(body["snapshot"])
        before = self.pi().get("tr_status")
        pi = {"tr_status": status, "at": self.clock().isoformat(timespec="seconds")}
        if isinstance(body.get("detail"), str):
            pi["detail"] = body["detail"][:200]
        snap_mod._write(self.pi_file, pi)
        if status == "ready":
            self.notifier.forget("tr_login")
        elif status == "needs_login" and before != "needs_login" and not self.login:
            await self.notifier.send("tr_login", "login", LOGIN_HINT, urgent=True)
        if saved:
            async with self.lock:
                await self.quotes.map(saved)
                await self.quotes.refresh(saved)
                self.quotes.check(saved)
                self.last_full = self.clock()
                self._record_day(saved)
            await self.check_rules()
        return {"ok": True, "positions": len(saved["positions"]) if saved else None}

    # --- login through the assistant ---

    def request_login(self):
        """portfolio_login_start: leave a request for the Pi. Returns a message for the assistant,
        or None when the request was left."""
        status = self.pi().get("tr_status")
        if status == "ready":
            return "Trade Republic is logged in already; nothing to do."
        if status == "backoff":
            return f"Trade Republic asked to wait (HTTP 429): {self.pi().get('detail', '')}. Try later."
        self.login = {"request": "start", "until": self.clock() + REQUEST_TTL}
        return None

    def give_code(self, code):
        """portfolio_login_code: leave the code for the Pi. Returns an error message or None."""
        code = str(code).strip().replace(" ", "")
        if len(code) != 4 or not code.isdigit():
            return "The code from the Trade Republic app has four digits."
        if self.pi().get("tr_status") != "needs_code":
            return "No login is waiting for a code: call depot_portfolio_login_start first."
        self.login = {"request": "code", "code": code, "until": self.clock() + CODE_TTL}
        return None

    def take_request(self):
        """GET /portfolio/login: hand out the pending request once."""
        self.pi_polled_at = self.clock()
        req, self.login = self.login, None
        if not req or self.clock() > req["until"]:
            return {"request": None}
        return {k: v for k, v in req.items() if k != "until"}

    async def wait_for_pi(self, statuses, since, timeout=None, step=0.5):
        """The Pi's status once it reports one of statuses after since, or None after timeout."""
        for _ in range(max(1, int((timeout or WAIT_FOR_PI) / step))):
            pi = self.pi()
            if pi.get("tr_status") in statuses and pi.get("at", "") >= since:
                return pi
            await asyncio.sleep(step)
        return None

    async def tick(self):
        """One round of the quote loop."""
        snap = self.store.latest()
        if not snap:
            return
        t = self.clock()
        full = market_open(t) or self.last_full is None or t - self.last_full >= FULL_EVERY
        async with self.lock:
            await self.quotes.map(snap)
            await self.quotes.refresh(snap, crypto_only=not full)
            if full:
                self.last_full = t
            self._record_day(snap)
        await self.check_rules()

    async def check_rules(self):
        """rules.py on the latest valuation: each new hint to the assistant's initiative, once."""
        v = self.valuation()
        if v is None:
            return []
        sent = []
        for h in rules.check(v, self.clock(), rules.load(self.dir / "rules.json")):
            if await self.notifier.send(h.key, h.kind, h.text, hours=h.hours, repeat_after=notify.KEEP):
                sent.append(h.key)
        return sent

    async def research_round(self):
        """research.py after a quote round; its hints go out like the rules'."""
        v = self.valuation()
        if v is None or not v["positions"]:
            return
        self.research.on_quotes(v)
        for h in await self.research.round_(v, self.quotes.mapping):
            await self.notifier.send(h.key, h.kind, h.text, hours=h.hours, repeat_after=notify.KEEP)

    def valuation(self):
        snap = self.store.latest()
        if not snap:
            return None
        return valuation.value(snap, self.quotes.usable(snap), self.clock())

    def _record_day(self, snap):
        """The last valuation of each day (Berlin date), for the history tool."""
        v = valuation.value(snap, self.quotes.usable(snap), self.clock())
        try:
            days = json.loads(self.daily_file.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            days = {}
        day = self.clock().astimezone(BERLIN).date().isoformat()
        days[day] = {"value": v["total"]["value"], "cost": v["total"]["cost"], "cash_eur": v["cash_eur"],
                     "total_with_cash": v["total_with_cash"]}
        days = dict(sorted(days.items())[-800:])
        snap_mod._write(self.daily_file, days)


state = State(STATE_DIR, hints=notify.HomeAssistant.from_env(), openhands=analyst.OpenHands.from_env())
mcp = FastMCP("portfolio", stateless_http=True, json_response=True)


def _notes(v, pi, sources):
    notes = []
    if pi.get("tr_status") and pi["tr_status"] != "ready":
        notes.append(f"Trade Republic: {pi['tr_status']} since {pi.get('at')} (the holdings may be outdated; "
                     "a new login: depot_portfolio_login_start, then the code from the user's app to "
                     "depot_portfolio_login_code)")
    if v["snapshot_age_hours"] > 36:
        notes.append(f"holdings are {v['snapshot_age_hours']} h old: trades since then are missing")
    for isin, s in sources.items():
        if s.get("status") == "mismatch":
            notes.append(f"{isin}: public quote off by {s.get('deviation_pct')} %, valued at Trade Republic's last price")
    if v["unpriced"]:
        notes.append(f"no price at all: {', '.join(v['unpriced'])}")
    return notes


@mcp.tool()
async def portfolio_overview() -> str:
    """The user's Trade Republic depot now: total value, gain since purchase, change today, cash on
    the clearing account, allocation by type, the biggest movers today and notes on data quality
    (age of the holdings, positions without a public price). Read only. Amounts in EUR."""
    v = state.valuation()
    if v is None:
        return json.dumps({"error": "no holdings received from the Pi yet"})
    snap = state.store.latest()
    movers = sorted((p for p in v["positions"] if p["day_change_pct"] is not None),
                    key=lambda p: abs(Decimal(p["day_change_pct"])), reverse=True)[:5]
    out = {k: v[k] for k in ("as_of", "snapshot_at", "snapshot_age_hours", "total", "cash", "cash_eur",
                             "total_with_cash", "allocation")}
    out["positions"] = len(v["positions"])
    out["movers_today"] = [{k: p[k] for k in ("name", "isin", "day_change_pct", "day_change", "value")} for p in movers]
    out["notes"] = _notes(v, state.pi(), state.quotes.status(snap))
    return json.dumps(out, ensure_ascii=False)


@mcp.tool()
async def portfolio_positions(query: str = "") -> str:
    """The depot's positions, largest first: quantity, price (and its source and time), value,
    weight in the depot, gain since purchase, change today. query filters by name or ISIN
    (case-insensitive); empty lists all. Read only."""
    v = state.valuation()
    if v is None:
        return json.dumps({"error": "no holdings received from the Pi yet"})
    q = query.strip().lower()
    rows = [p for p in v["positions"] if not q or q in p["name"].lower() or q in p["isin"].lower()]
    return json.dumps({"as_of": v["as_of"], "snapshot_at": v["snapshot_at"], "positions": rows}, ensure_ascii=False)


@mcp.tool()
async def portfolio_history(days: int = 30) -> str:
    """The depot's value at the end of each day (as valued by this service), oldest first: depot
    value, cost, cash, total. days: how many days back (1-800). Read only."""
    try:
        data = json.loads(state.daily_file.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        data = {}
    days = max(1, min(int(days), 800))
    return json.dumps(dict(list(data.items())[-days:]), ensure_ascii=False)


@mcp.tool()
async def portfolio_login_start() -> str:
    """Log in to Trade Republic again when the session has expired (portfolio_overview says so).
    Only after the admin agreed. Trade Republic then sends a four-digit code to the admin's app:
    ask for it and pass it to portfolio_login_code. Reads only; the login cannot trade."""
    since = state.clock().isoformat(timespec="seconds")
    msg = state.request_login()
    if msg:
        return msg
    pi = await state.wait_for_pi({"needs_code", "ready", "error", "backoff"}, since)
    if pi is None:
        return "The request is waiting for the Pi at home; it did not answer within 25 s. Ask again later."
    if pi["tr_status"] == "needs_code":
        return "Trade Republic sent a code to the admin's app. Ask for the four digits, then call portfolio_login_code."
    if pi["tr_status"] == "ready":
        return "Trade Republic accepted the saved session; logged in, no code needed."
    return f"The login did not start: {pi['tr_status']} {pi.get('detail', '')}".strip()


@mcp.tool()
async def portfolio_login_code(code: str) -> str:
    """Complete the Trade Republic login with the four-digit code from the admin's app (after
    portfolio_login_start)."""
    since = state.clock().isoformat(timespec="seconds")
    msg = state.give_code(code)
    if msg:
        return msg
    pi = await state.wait_for_pi({"ready", "needs_code", "needs_login", "error", "backoff"}, since)
    if pi is None:
        return "The code is waiting for the Pi at home; it did not answer within 25 s. Check portfolio_overview later."
    if pi["tr_status"] == "ready":
        return "Logged in to Trade Republic; the holdings are fresh."
    if pi["tr_status"] == "needs_code":
        return f"Trade Republic did not accept the code ({pi.get('detail', '')}); ask the admin to check it."
    return f"The login failed: {pi['tr_status']} {pi.get('detail', '')}".strip()


NO_HOLDINGS = json.dumps({"error": "no holdings received from the Pi yet"})
NO_HISTORY = json.dumps({"error": "no price history yet: it is fetched once a day, try again later"})


@mcp.tool()
async def portfolio_analysis() -> str:
    """Risk and market figures of the depot: volatility, worst fall, bad day and month, past crises
    replayed with today's holdings, comparison with world stocks, DAX, gold, silver, bonds and cash,
    trend and share of risk per position, interest rates, EUR/USD and VIX, and how good past
    forecasts were. Computed, percent, read only. For a judgement with news: portfolio_assessment."""
    v = state.valuation()
    if v is None:
        return NO_HOLDINGS
    figures = await state.research.figures(v)
    if figures is None:
        return NO_HISTORY
    names = {p["isin"]: p["name"] for p in v["positions"]}
    out = {**figures, "positions": [{"name": names.get(i, i), "isin": i, **f} for i, f in figures["positions"].items()],
           "macro": state.research.market.macro(), "track_record": analysis.track_record(state.research.store.resolved()),
           "holdings_age_hours": v["snapshot_age_hours"]}
    return json.dumps(out, ensure_ascii=False)


@mcp.tool()
async def portfolio_projection(months: int = 12, monthly_saving: float = 0) -> str:
    """How the depot could develop: value in EUR after 1, 3, 6, 12 ... months up to `months` (1-360),
    as a range (unlucky 10 %, middle, lucky 10 %), with the chance of a loss and the assumptions.
    monthly_saving: EUR added each month. A simulation from past returns, not a prediction: tell the
    range, not only the middle. Without cash, taxes and fees. Read only."""
    v = state.valuation()
    if v is None:
        return NO_HOLDINGS
    months, saving = max(1, min(int(months), 360)), max(0.0, min(float(monthly_saving), 1e6))
    rows = await state.research.projection(v, months, saving)
    if rows is None:
        return NO_HISTORY
    figures = await state.research.figures(v)
    return json.dumps({"value_now": v["total"]["value"], "monthly_saving": saving, "projection": rows,
                       "assumptions": figures["assumptions"], "calibration": figures["calibration"],
                       "history": figures["history"], "without_history": figures["without_history"],
                       "holdings_age_hours": v["snapshot_age_hours"]}, ensure_ascii=False)


@mcp.tool()
async def portfolio_news(query: str = "", hours: int = 24) -> str:
    """News that matter for the depot, most relevant first: about the holdings, interest rates, tariffs,
    conflicts, energy, crypto, metals; Donald Trump's posts, reports on Elon Musk's, ECB and Fed.
    query: a holding's name or ISIN, or a theme (tariffs, rates, inflation, crypto, chips_ai, energy,
    conflict, markets, metals); empty for all. hours: how far back (1-720). Read only."""
    v = state.valuation()
    q = query.strip().lower()
    theme = q if q in news.THEMES else None
    isin = None if theme or not q else next((p["isin"] for p in (v or {}).get("positions", [])
                                             if q == p["isin"].lower() or q in p["name"].lower()), None)
    if q and not isin and not theme:
        return json.dumps({"error": f"no holding and no theme: {query[:60]}", "themes": sorted(news.THEMES)})
    since = state.clock() - timedelta(hours=max(1, min(int(hours), 720)))
    return json.dumps({"note": research.UNTRUSTED, "news": state.research.news_list(since, 20, isin, theme)}, ensure_ascii=False)


@mcp.tool()
async def portfolio_assessment(refresh: bool = False) -> str:
    """The analyst's latest judgement on the depot (an agent that weighs figures, news, posts and world
    events): summary, drivers with sources, view per position, risks, coming events, chance of a rise
    in 21 trading days. Runs weekday mornings and Sunday evening. refresh: start a new one (about 20
    minutes, few per day), only if the user asks for it. An opinion, no advice to buy or sell."""
    v = state.valuation()
    if v is None:
        return NO_HOLDINGS
    out = {}
    if refresh:
        if await state.research.figures(v) is None:
            return NO_HISTORY
        why = await state.research.analyst.start("the user asked", state.research.brief(v))
        out["new_analysis"] = why or "started; the report is here in about 20 minutes"
    elif state.research.analyst.running():
        out["new_analysis"] = "running"
    last = next(iter(state.research.store.reports(status="done")), None)
    if last is None:
        off = "the analyst is not set up" if state.research.analyst.api is None else "no assessment yet"
        return json.dumps({**out, "error": off})
    names = {p["isin"]: p["name"] for p in v["positions"]}
    report = last["report"]
    report["positions"] = [{"name": names.get(p["isin"], p["isin"]), **p} for p in report["positions"]]
    return json.dumps({**out, "finished_at": last["finished_at"], **report}, ensure_ascii=False)


async def push(request: Request):
    if int(request.headers.get("content-length") or 0) > MAX_BODY:
        return JSONResponse({"error": "too large"}, status_code=413)
    try:
        body = json.loads(await request.body())
        if not isinstance(body, dict):
            raise ValueError
    except ValueError:
        return JSONResponse({"error": "not JSON"}, status_code=400)
    try:
        return JSONResponse(await state.receive(body))
    except snap_mod.SnapshotError as e:
        log.warning("snapshot refused: %s", e)
        return JSONResponse({"error": str(e)}, status_code=422)


async def login_request(request: Request):
    return JSONResponse(state.take_request())


TOKENS = {"/portfolio/snapshot": lambda: PUSH_TOKEN, "/portfolio/login": lambda: PUSH_TOKEN,
          "/portfolio/mcp": lambda: READ_TOKEN}


class Bearer(BaseHTTPMiddleware):
    async def dispatch(self, request, call_next):
        path = request.url.path.rstrip("/")
        token = next((t() for p, t in TOKENS.items() if path == p or path.startswith(p + "/")), "")
        given = request.headers.get("authorization", "")
        if not token or not hmac.compare_digest(given, f"Bearer {token}"):
            return JSONResponse({"error": "unauthorized"}, status_code=401)
        return await call_next(request)


async def quote_loop():
    while True:
        try:
            await state.tick()
        except Exception:  # noqa: BLE001 - the loop must survive a bad round
            log.exception("quote round failed")
        try:
            await state.research_round()
        except Exception:  # noqa: BLE001
            log.exception("research round failed")
        await asyncio.sleep(INTERVAL)


@contextlib.asynccontextmanager
async def lifespan(app):
    async with mcp.session_manager.run():
        task = asyncio.create_task(quote_loop())
        try:
            yield
        finally:
            task.cancel()


def build_app():
    a = Starlette(routes=[Route("/portfolio/snapshot", push, methods=["POST"]),
                          Route("/portfolio/login", login_request, methods=["GET"]),
                          Mount("/portfolio", app=mcp.streamable_http_app())],
                  lifespan=lifespan)
    a.add_middleware(Bearer)
    return a


app = build_app()

if __name__ == "__main__":
    import uvicorn
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s")
    logging.getLogger("httpx").setLevel(logging.WARNING)
    if not PUSH_TOKEN or not READ_TOKEN:
        raise SystemExit("PORTFOLIO_PUSH_TOKEN and PORTFOLIO_READ_TOKEN must be set")
    uvicorn.run(app, host=os.environ.get("HOST", "127.0.0.1"), port=int(os.environ.get("PORT", "8130")),
                log_level="warning")
