"""The depot watch on the server (#53): receives the Pi's snapshots, values them with public quotes
and offers reading MCP tools. It never sees the Trade Republic session.

  POST /portfolio/snapshot   the Pi's push (bearer PORTFOLIO_PUSH_TOKEN): {"tr_status", "at",
                             "snapshot"?}; the snapshot is validated (snapshot.validate)
  /portfolio/mcp             MCP, Streamable HTTP (bearer PORTFOLIO_READ_TOKEN): portfolio_overview,
                             portfolio_positions, portfolio_history

Quotes: every 15 minutes while Lang & Schwarz trades (Mon-Fri 07:30-23:00 Berlin), crypto only
otherwise, with a full refresh every 3 hours. Environment: STATE_DIR (/data), HOST, PORT
(127.0.0.1:8130), the two tokens.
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

import quotes as quotes_mod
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


def now():
    return datetime.now(timezone.utc)


def market_open(t):
    local = t.astimezone(BERLIN)
    return local.weekday() < 5 and MARKET_OPEN <= local.time() < MARKET_CLOSE


class State:
    """The server's state: snapshots, quotes, the Pi's last word, the daily values."""

    def __init__(self, directory, get_json=quotes_mod.httpx_get_json, clock=now):
        self.dir = Path(directory)
        self.dir.mkdir(parents=True, exist_ok=True)
        self.store = snap_mod.Store(self.dir / "snapshots")
        self.quotes = quotes_mod.Quotes(self.dir / "quotes", get_json=get_json, now=clock)
        self.clock = clock
        self.pi_file = self.dir / "pi.json"
        self.daily_file = self.dir / "daily.json"
        self.last_full = None
        self.lock = asyncio.Lock()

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
        pi = {"tr_status": status, "at": self.clock().isoformat(timespec="seconds")}
        if isinstance(body.get("detail"), str):
            pi["detail"] = body["detail"][:200]
        snap_mod._write(self.pi_file, pi)
        if saved:
            async with self.lock:
                await self.quotes.map(saved)
                await self.quotes.refresh(saved)
                self.quotes.check(saved)
                self.last_full = self.clock()
                self._record_day(saved)
        return {"ok": True, "positions": len(saved["positions"]) if saved else None}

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


state = State(STATE_DIR)
mcp = FastMCP("portfolio", stateless_http=True, json_response=True)


def _notes(v, pi, sources):
    notes = []
    if pi.get("tr_status") and pi["tr_status"] != "ready":
        notes.append(f"Trade Republic: {pi['tr_status']} since {pi.get('at')} (the holdings may be outdated; "
                     "a new login needs a code from the user's app)")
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


TOKENS = {"/portfolio/snapshot": lambda: PUSH_TOKEN, "/portfolio/mcp": lambda: READ_TOKEN}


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
