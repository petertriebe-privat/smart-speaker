"""Public quotes for the depot's ISINs (#53), so the server values the holdings without Trade
Republic.

Sources (checked 2026-12-04):
- Lang & Schwarz (ls-tc.de), the exchange Trade Republic trades on, for stocks, ETFs, funds and
  bonds: the search finds the instrument by ISIN, the chart data gives the last price (EUR) and the
  previous day's close. Unofficial website endpoints.
- CoinGecko for crypto (Trade Republic's crypto ISINs are XF000<symbol><digits>): the price in EUR
  and the 24-hour change; "previous_close" is the price 24 hours ago.
Yahoo Finance was left out: it answered 429 to most requests.

The mapping ISIN -> source is kept in mapping.json and checked against Trade Republic's own price
whenever a fresh snapshot arrives: a source more than MISMATCH_PCT off is not used (status
"mismatch"), so a wrong instrument, exchange or unit never values the depot. Positions without a
usable source are valued at Trade Republic's price from the snapshot (valuation.py).
"""

import asyncio
import json
import logging
import os
import re
from datetime import datetime, timedelta, timezone
from decimal import Decimal, InvalidOperation
from pathlib import Path

log = logging.getLogger("portfolio.quotes")

LS_SEARCH = "https://www.ls-tc.de/_rpc/json/.lstc/instrument/search/main"
LS_CHART = "https://www.ls-tc.de/_rpc/json/instrument/chart/dataForInstrument"
CG_SEARCH = "https://api.coingecko.com/api/v3/search"
CG_PRICE = "https://api.coingecko.com/api/v3/simple/price"
USER_AGENT = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"

MISMATCH_PCT = Decimal(5)
FRESH_SNAPSHOT = timedelta(hours=2)   # only a fresh Trade Republic price is a fair comparison
RETRY_UNMAPPED = timedelta(days=1)
CRYPTO_ISIN = re.compile(r"XF000([A-Z]{2,6})\d{2,5}")
PAUSE = 0.3  # seconds between requests to one source


def _now():
    return datetime.now(timezone.utc)


def _iso_ms(ms):
    return datetime.fromtimestamp(ms / 1000, timezone.utc).isoformat(timespec="seconds")


def _dec(value):
    try:
        d = Decimal(str(value))
    except (InvalidOperation, ValueError):
        return None
    return d if d.is_finite() and d > 0 else None


def _s(d):
    """A decimal as plain text: 129 not 129.0, 100 not 1E+2."""
    return format(d.normalize(), "f")


def crypto_symbol(isin, type_):
    m = CRYPTO_ISIN.fullmatch(isin)
    if m:
        return m.group(1)
    return None if type_ != "crypto" else ""


async def httpx_get_json(url, params=None):
    import httpx
    async with httpx.AsyncClient(timeout=20, headers={"User-Agent": USER_AGENT}) as client:
        r = await client.get(url, params=params)
        r.raise_for_status()
        return r.json()


def parse_ls_chart(data):
    """Last price, its time and the previous close from L&S's chart data; None if there is none."""
    series = (data or {}).get("series") or {}
    points = ((series.get("intraday") or {}).get("data") or []) or ((series.get("history") or {}).get("data") or [])
    if not points:
        return None
    ms, price = points[-1][0], _dec(points[-1][1])
    if price is None:
        return None
    prev = None
    for line in ((data.get("info") or {}).get("plotlines") or []):
        if line.get("id") == "previousDay":
            prev = _dec(line.get("value"))
    return {"price": _s(price), "previous_close": _s(prev) if prev else None,
            "time": _iso_ms(ms), "source": "lang_schwarz"}


class Quotes:
    """mapping.json and quotes.json in state_dir. get_json(url, params) is the HTTP access."""

    def __init__(self, state_dir, get_json=httpx_get_json, now=_now, pause=PAUSE):
        self.dir = Path(state_dir)
        self.dir.mkdir(parents=True, exist_ok=True)
        self.get_json, self.now, self.pause = get_json, now, pause
        self.mapping_file = self.dir / "mapping.json"
        self.quotes_file = self.dir / "quotes.json"
        self.mapping = self._load(self.mapping_file)
        self.quotes = self._load(self.quotes_file)

    @staticmethod
    def _load(path):
        try:
            return json.loads(path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return {}

    @staticmethod
    def _save(path, data):
        tmp = path.with_suffix(".tmp")
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(data, f, ensure_ascii=False, indent=1)
        os.replace(tmp, path)

    # --- mapping ---

    async def _find(self, position):
        """(source, id) for one position, or (None, reason)."""
        isin, type_ = position["isin"], position.get("type", "")
        symbol = crypto_symbol(isin, type_)
        if symbol is not None:
            if not symbol:
                return None, "crypto without a symbol in its ISIN"
            found = await self.get_json(CG_SEARCH, {"query": symbol})
            coins = [c for c in (found or {}).get("coins", []) if str(c.get("symbol", "")).upper() == symbol]
            coins.sort(key=lambda c: c.get("market_cap_rank") or 10**9)
            return ("coingecko", coins[0]["id"]) if coins else (None, f"no coin {symbol}")
        found = await self.get_json(LS_SEARCH, {"q": isin, "localeId": 2})
        for hit in found or []:
            if hit.get("isin") == isin and hit.get("instrumentId"):
                return "lang_schwarz", str(hit["instrumentId"])
        return None, "not found at Lang & Schwarz"

    async def map(self, snapshot):
        """Find a source for every position without one (unmapped ones again after a day)."""
        changed = False
        for p in snapshot["positions"]:
            m = self.mapping.get(p["isin"])
            if m and (m.get("source") or self.now() - datetime.fromisoformat(m["checked_at"]) < RETRY_UNMAPPED):
                continue
            try:
                source, ident = await self._find(p)
            except Exception as e:  # noqa: BLE001 - one source down must not stop the rest
                log.warning("mapping %s failed: %s", p["isin"], type(e).__name__)
                continue
            entry = {"checked_at": self.now().isoformat(timespec="seconds"), "status": "new"}
            if source:
                entry.update(source=source, id=ident)
            else:
                entry.update(source=None, status="unmapped", note=ident)
            self.mapping[p["isin"]] = entry
            changed = True
            await asyncio.sleep(self.pause)
        if changed:
            self._save(self.mapping_file, self.mapping)

    # --- quotes ---

    async def refresh(self, snapshot, crypto_only=False):
        """Fetch quotes for the snapshot's mapped positions. Returns the usable quotes by ISIN."""
        isins = {p["isin"] for p in snapshot["positions"]}
        coins = {}
        for isin in sorted(isins):
            m = self.mapping.get(isin) or {}
            if m.get("source") == "coingecko":
                coins[m["id"]] = isin
            elif m.get("source") == "lang_schwarz" and not crypto_only:
                try:
                    q = parse_ls_chart(await self.get_json(LS_CHART, {"instrumentId": m["id"]}))
                except Exception as e:  # noqa: BLE001
                    log.warning("quote %s failed: %s", isin, type(e).__name__)
                    q = None
                if q:
                    self.quotes[isin] = q
                await asyncio.sleep(self.pause)
        if coins:
            try:
                data = await self.get_json(CG_PRICE, {"ids": ",".join(sorted(coins)), "vs_currencies": "eur",
                                                      "include_24hr_change": "true",
                                                      "include_last_updated_at": "true"})
            except Exception as e:  # noqa: BLE001
                log.warning("crypto quotes failed: %s", type(e).__name__)
                data = {}
            for cid, isin in coins.items():
                d = (data or {}).get(cid) or {}
                price, change = _dec(d.get("eur")), d.get("eur_24h_change")
                if price is None:
                    continue
                prev = None
                if isinstance(change, (int, float)) and change > -100:
                    prev = (price / (1 + Decimal(str(change)) / 100)).quantize(Decimal("0.0001"))
                t = d.get("last_updated_at")
                self.quotes[isin] = {"price": _s(price), "previous_close": _s(prev) if prev else None,
                                     "time": _iso_ms(t * 1000) if isinstance(t, (int, float)) else None,
                                     "source": "coingecko"}
        self._save(self.quotes_file, self.quotes)
        return self.usable(snapshot)

    def check(self, snapshot):
        """Compare each quote with Trade Republic's price of a fresh snapshot; a source too far off
        becomes "mismatch" and is not used. Returns the ISINs that changed status."""
        fetched = datetime.fromisoformat(snapshot["fetched_at"])
        if self.now() - fetched > FRESH_SNAPSHOT:
            return []
        changed = []
        for p in snapshot["positions"]:
            m, q, tr = self.mapping.get(p["isin"]), self.quotes.get(p["isin"]), _dec(p.get("tr_price"))
            if not m or not m.get("source") or not q or tr is None:
                continue
            off = abs(Decimal(q["price"]) - tr) / tr * 100
            status = "mismatch" if off > MISMATCH_PCT else "ok"
            if m.get("status") != status:
                changed.append(p["isin"])
                (log.warning if status == "mismatch" else log.info)("%s: %s %s%% off Trade Republic", p["isin"], m["source"], f"{off:.1f}")
            m.update(status=status, deviation_pct=f"{off:.2f}", checked_at=self.now().isoformat(timespec="seconds"))
        self._save(self.mapping_file, self.mapping)
        return changed

    def usable(self, snapshot):
        """Quotes of mapped positions that passed (or have not yet met) the check."""
        out = {}
        for p in snapshot["positions"]:
            m = self.mapping.get(p["isin"]) or {}
            if m.get("source") and m.get("status") != "mismatch" and p["isin"] in self.quotes:
                out[p["isin"]] = self.quotes[p["isin"]]
        return out

    def status(self, snapshot):
        """Per position: source, status and deviation, for the tools and the log."""
        return {p["isin"]: {k: (self.mapping.get(p["isin"]) or {}).get(k)
                            for k in ("source", "status", "deviation_pct", "note")}
                for p in snapshot["positions"]}
