"""Daily price histories and macro series for the depot analysis. Public sources without a key,
checked from the server on 2026-12-16:

- Lang & Schwarz's chart data: daily closes in EUR back to the listing (12 years and more), for the
  holdings and the benchmarks below. Prices only: no distributions.
- Binance's public market data (data-api.binance.vision): daily crypto closes in EUR, 1000 per
  request; CoinGecko (365 days) for coins Binance does not trade in EUR.
- ECB Data Portal: deposit rate, AAA government bond yields, EUR/USD, inflation.
- FRED's CSV export: US yields, Fed funds rate, VIX. It refuses requests that pretend to be a
  browser; an honest user agent works.

Everything is fetched once a day. A source that fails is left alone for a growing time (Backoff).
"""

import asyncio
import csv
import io
import logging
from datetime import datetime, timedelta, timezone

import quotes

log = logging.getLogger("portfolio.market")

USER_AGENT = "portfolio-watch/1.0"
BENCHMARKS = {  # series: (ISIN at Lang & Schwarz, name)
    "world": ("IE00B4L5Y983", "MSCI World ETF"),
    "sp500": ("IE00B5BMR087", "S&P 500 ETF"),
    "dax": ("DE0005933931", "DAX ETF"),
    "gold": ("DE000A0S9GB0", "gold (Xetra-Gold)"),
    "silver": ("JE00B1VS3333", "silver (physical ETC)"),
    "us_bonds": ("IE00B1FZS798", "US Treasuries 7-10 years ETF"),
    "money_market": ("LU0290358497", "EUR overnight rate ETF"),
}
ECB = "https://data-api.ecb.europa.eu/service/data/"
FRED = "https://fred.stlouisfed.org/graph/fredgraph.csv"
MACRO = {  # series: (source, key, name)
    "ecb_deposit_rate": ("ecb", "FM/D.U2.EUR.4F.KR.DFR.LEV", "ECB deposit rate, %"),
    "euro_yield_2y": ("ecb", "YC/B.U2.EUR.4F.G_N_A.SV_C_YM.SR_2Y", "euro area AAA yield 2 years, %"),
    "euro_yield_10y": ("ecb", "YC/B.U2.EUR.4F.G_N_A.SV_C_YM.SR_10Y", "euro area AAA yield 10 years, %"),
    "eur_usd": ("ecb", "EXR/D.USD.EUR.SP00.A", "USD per EUR"),
    "fed_funds_rate": ("fred", "DFF", "effective Fed funds rate, %"),
    "us_yield_2y": ("fred", "DGS2", "US yield 2 years, %"),
    "us_yield_10y": ("fred", "DGS10", "US yield 10 years, %"),
    "vix": ("fred", "VIXCLS", "VIX, expected volatility of US stocks"),
}
BINANCE = "https://data-api.binance.vision/api/v3/klines"
CG_CHART = "https://api.coingecko.com/api/v3/coins/{}/market_chart"
CRYPTO_START = datetime(2020, 1, 1, tzinfo=timezone.utc)
OFF_QUOTE = 0.15  # a history that ends this far from the current quote is another instrument
MAX_BYTES = 4 * 1024 * 1024


async def httpx_get_text(url, params=None):
    import httpx
    async with httpx.AsyncClient(timeout=30, headers={"User-Agent": USER_AGENT}, follow_redirects=True) as client:
        async with client.stream("GET", url, params=params) as r:
            r.raise_for_status()
            body = b""
            async for chunk in r.aiter_bytes():
                body += chunk
                if len(body) > MAX_BYTES:
                    raise ValueError("answer too large")
            return body.decode("utf-8-sig", "replace")


class Backoff:
    """Leaves a failing source alone: 15 minutes, doubled up to a day; after HTTP 429 at least 6 h."""

    def __init__(self, clock):
        self.clock, self.until, self.fails = clock, {}, {}

    def ready(self, source):
        until = self.until.get(source)
        return until is None or self.clock() >= until

    def ok(self, source):
        self.until.pop(source, None)
        self.fails.pop(source, None)

    def failed(self, source, error):
        n = self.fails[source] = self.fails.get(source, 0) + 1
        wait = min(timedelta(minutes=15) * 2 ** (n - 1), timedelta(days=1))
        status = getattr(getattr(error, "response", None), "status_code", None)
        if status == 429:
            wait = max(wait, timedelta(hours=6))
        self.until[source] = self.clock() + wait
        log.warning("%s failed (%s %s), next try in %s", source, type(error).__name__, status or "", wait)


def _day(ms):
    return datetime.fromtimestamp(ms / 1000, timezone.utc).date().isoformat()


def parse_ls_history(data, today):
    """{day: close} from Lang & Schwarz's chart data, without today's unfinished day."""
    points = (((data or {}).get("series") or {}).get("history") or {}).get("data") or []
    return {_day(p[0]): float(p[1]) for p in points
            if isinstance(p[1], (int, float)) and p[1] > 0 and _day(p[0]) < today}


def parse_csv(text, day_column, value_column):
    out = {}
    for row in csv.DictReader(io.StringIO(text)):
        try:
            out[row[day_column]] = float(row[value_column])
        except (KeyError, TypeError, ValueError):
            continue  # FRED leaves holidays empty
    return out


class Market:
    def __init__(self, store, get_json, get_text, clock, pause=1.0):
        self.store, self.get_json, self.get_text = store, get_json, get_text
        self.clock, self.pause, self.backoff = clock, pause, Backoff(clock)

    async def _ls(self, instrument):
        return parse_ls_history(await self.get_json(quotes.LS_CHART, {"instrumentId": instrument}),
                                self.clock().date().isoformat())

    async def _crypto(self, isin, coin):
        symbol, today = quotes.crypto_symbol(isin, "crypto"), self.clock().date().isoformat()
        known = self.store.last(isin)
        start = datetime.fromisoformat(known[0][0] + "T00:00:00+00:00") if known else CRYPTO_START
        days = {}
        try:
            while symbol:
                rows = await self.get_json(BINANCE, {"symbol": f"{symbol}EUR", "interval": "1d", "limit": 1000,
                                                     "startTime": int(start.timestamp() * 1000)})
                days.update({_day(r[0]): float(r[4]) for r in rows})
                if len(rows) < 1000:
                    break
                start = datetime.fromtimestamp(rows[-1][0] / 1000, timezone.utc) + timedelta(days=1)
                await asyncio.sleep(self.pause)
        except Exception as e:  # noqa: BLE001 - not traded there: CoinGecko has a year
            log.info("%s: no EUR history at Binance (%s)", isin, type(e).__name__)
        if not days:
            data = await self.get_json(CG_CHART.format(coin), {"vs_currency": "eur", "days": 365, "interval": "daily"})
            days = {_day(p[0]): float(p[1]) for p in data["prices"]}
        return {d: c for d, c in days.items() if d < today}

    async def _macro(self, source, key):
        if source == "ecb":
            text = await self.get_text(ECB + key, {"format": "csvdata", "startPeriod": "2015-01-01", "detail": "dataonly"})
            return parse_csv(text, "TIME_PERIOD", "OBS_VALUE")
        return parse_csv(await self.get_text(FRED, {"id": key, "cosd": "2015-01-01"}), "observation_date", key)

    async def _one(self, series, fetch, quote=None):
        """Fetch and keep one series; a failure keeps what is there. True if it was updated."""
        if not self.backoff.ready(series):
            return False
        try:
            days = await fetch()
            if not days:
                raise ValueError("empty")
        except Exception as e:  # noqa: BLE001 - one source down must not stop the rest
            self.backoff.failed(series, e)
            return False
        finally:
            await asyncio.sleep(self.pause)
        self.backoff.ok(series)
        last = days[max(days)]
        if quote and abs(last / quote - 1) > OFF_QUOTE and len(days) > 1:
            previous = sorted(days)[-2]
            if abs(days[previous] / quote - 1) > OFF_QUOTE:
                log.warning("%s: the history ends at %s, the quote is %s: not used", series, last, quote)
                return False
        self.store.save_prices(series, days)
        return True

    async def update(self, mapping, quoted):
        """All series once. mapping: quotes.Quotes.mapping, quoted: {isin: current price} of the
        holdings. Returns the series that could not be updated."""
        jobs = []
        for isin, price in quoted.items():
            m = mapping.get(isin) or {}
            if m.get("status") == "mismatch" or not m.get("source"):
                continue
            if m["source"] == "coingecko":
                jobs.append((isin, lambda i=isin, c=m["id"]: self._crypto(i, c), price))
            else:
                jobs.append((isin, lambda n=m["id"]: self._ls(n), price))
        for series, (isin, _) in BENCHMARKS.items():
            jobs.append((series, lambda i=isin: self._benchmark(i), None))
        for series, (source, key, _) in MACRO.items():
            jobs.append((series, lambda s=source, k=key: self._macro(s, k), None))
        return [series for series, fetch, price in jobs if not await self._one(series, fetch, price)]

    async def _benchmark(self, isin):
        ids = self.store.get("benchmark_ids", {})
        if isin not in ids:
            hits = await self.get_json(quotes.LS_SEARCH, {"q": isin, "localeId": 2})
            ids[isin] = next(str(h["instrumentId"]) for h in hits or [] if h.get("isin") == isin)
            self.store.set("benchmark_ids", ids)
        return await self._ls(ids[isin])

    def macro(self):
        """Each macro series now, and its change over a month and a year."""
        out = {}
        for series, (_, _, name) in MACRO.items():
            last = self.store.last(series)
            if not last:
                continue
            day, value = last[0]
            out[series] = {"name": name, "value": round(value, 4), "day": day}
            for label, back in (("change_1m", 30), ("change_1y", 365)):
                then = datetime.fromisoformat(day).date() - timedelta(days=back)
                old = self.store.prices(series, (then - timedelta(days=10)).isoformat())
                old = [v for d, v in old.items() if d <= then.isoformat()]
                if old:
                    out[series][label] = round(value - old[-1], 4)
        return out
