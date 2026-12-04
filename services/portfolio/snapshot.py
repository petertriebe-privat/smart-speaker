"""The holdings at one point in time (#53): made on the Pi from tr_source's fetch, checked and
kept on the server.

A snapshot carries no session, no account number and no personal data: ISIN, name, type,
quantity, average buy-in, Trade Republic's price, the cash balance and when it was fetched.

    {"version": 1, "fetched_at": "2026-12-04T22:16:42+00:00", "source": "trade_republic",
     "positions": [{"isin", "name", "type", "quantity", "average_buy_in", "tr_price",
                    "tr_price_time"}],
     "cash": [{"amount", "currency"}]}

Amounts are decimal strings. The server accepts only what validate() passes: the snapshot comes
over the network, from the Pi.
"""

import json
import os
import re
from datetime import datetime, timezone
from decimal import Decimal, InvalidOperation
from pathlib import Path

VERSION = 1
ISIN = re.compile(r"[A-Z]{2}[A-Z0-9]{9}[0-9]")
CURRENCY = re.compile(r"[A-Z]{3}")
MAX_POSITIONS = 500
HISTORY_KEEP = 400  # snapshots kept; a few a day is more than a year


class SnapshotError(ValueError):
    pass


def iso(ts):
    return datetime.fromtimestamp(ts, timezone.utc).isoformat(timespec="seconds")


def make(holdings):
    """A snapshot from TRSource.fetch_holdings()."""
    positions = []
    for p in holdings["positions"]:
        t = p.get("price_time")
        positions.append({
            "isin": p["isin"],
            "name": p.get("name") or p["isin"],
            "type": p.get("type") or "",
            "quantity": p["quantity"],
            "average_buy_in": p["average_buy_in"],
            "tr_price": p.get("price"),
            "tr_price_time": iso(t / 1000) if isinstance(t, (int, float)) else None,
        })
    snap = {"version": VERSION, "fetched_at": iso(holdings["fetched_at"]), "source": "trade_republic",
            "positions": positions, "cash": [dict(c) for c in holdings["cash"]]}
    return validate(snap)


def _decimal(value, what, allow_none=False):
    if value is None and allow_none:
        return None
    try:
        d = Decimal(str(value))
    except (InvalidOperation, ValueError):
        raise SnapshotError(f"{what}: not a number") from None
    if not d.is_finite() or d < 0:
        raise SnapshotError(f"{what}: not a finite amount >= 0")
    return str(d)


def _time(value, what, allow_none=False):
    if value is None and allow_none:
        return None
    try:
        t = datetime.fromisoformat(str(value))
    except ValueError:
        raise SnapshotError(f"{what}: not an ISO time") from None
    if t.tzinfo is None:
        raise SnapshotError(f"{what}: no time zone")
    return t.isoformat(timespec="seconds")


def _text(value, what, limit=120):
    if not isinstance(value, str):
        raise SnapshotError(f"{what}: not text")
    value = "".join(ch for ch in value if ch.isprintable()).strip()
    return value[:limit]


def validate(snap):
    """The snapshot as stored: known fields only, checked and normalised. Raises SnapshotError."""
    if not isinstance(snap, dict) or snap.get("version") != VERSION:
        raise SnapshotError("unknown snapshot version")
    raw_positions = snap.get("positions")
    if not isinstance(raw_positions, list) or len(raw_positions) > MAX_POSITIONS:
        raise SnapshotError("positions: not a list or too many")
    positions, seen = [], set()
    for i, p in enumerate(raw_positions):
        if not isinstance(p, dict):
            raise SnapshotError(f"position {i}: not an object")
        isin = p.get("isin")
        if not isinstance(isin, str) or not ISIN.fullmatch(isin):
            raise SnapshotError(f"position {i}: not an ISIN")
        if isin in seen:
            raise SnapshotError(f"position {i}: {isin} twice")
        seen.add(isin)
        positions.append({
            "isin": isin,
            "name": _text(p.get("name") or isin, f"{isin} name"),
            "type": _text(p.get("type") or "", f"{isin} type", 20),
            "quantity": _decimal(p.get("quantity"), f"{isin} quantity"),
            "average_buy_in": _decimal(p.get("average_buy_in"), f"{isin} average_buy_in"),
            "tr_price": _decimal(p.get("tr_price"), f"{isin} tr_price", allow_none=True),
            "tr_price_time": _time(p.get("tr_price_time"), f"{isin} tr_price_time", allow_none=True),
        })
    cash = []
    for i, c in enumerate(snap.get("cash") or []):
        if not isinstance(c, dict) or not CURRENCY.fullmatch(str(c.get("currency", ""))):
            raise SnapshotError(f"cash {i}: no currency")
        cash.append({"amount": _decimal(c.get("amount"), f"cash {i}"), "currency": c["currency"]})
    if len(cash) > 10:
        raise SnapshotError("cash: too many accounts")
    return {"version": VERSION, "fetched_at": _time(snap.get("fetched_at"), "fetched_at"),
            "source": "trade_republic", "positions": positions, "cash": cash}


def _write(path, data):
    tmp = path.with_suffix(".tmp")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        json.dump(data, f, ensure_ascii=False, separators=(",", ":"))
    os.replace(tmp, path)


class Store:
    """latest.json and history/<fetched_at>.json in a directory; files 0600."""

    def __init__(self, directory):
        self.dir = Path(directory)
        self.history = self.dir / "history"
        self.history.mkdir(parents=True, exist_ok=True)
        self.latest_file = self.dir / "latest.json"

    def save(self, snap):
        snap = validate(snap)
        latest = self.latest()
        if latest and latest["fetched_at"] > snap["fetched_at"]:
            raise SnapshotError("older than the stored snapshot")
        stamp = re.sub(r"[^0-9T]", "", snap["fetched_at"][:19])
        _write(self.history / f"{stamp}.json", snap)
        _write(self.latest_file, snap)
        for old in sorted(self.history.glob("*.json"))[:-HISTORY_KEEP]:
            old.unlink(missing_ok=True)
        return snap

    def latest(self):
        try:
            return json.loads(self.latest_file.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return None

    def all(self, limit=None):
        files = sorted(self.history.glob("*.json"))
        if limit:
            files = files[-limit:]
        return [json.loads(f.read_text(encoding="utf-8")) for f in files]
