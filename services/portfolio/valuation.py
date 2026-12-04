"""The depot's value (#53): a snapshot's holdings at the latest quotes. Pure: no network, no state.

quotes: {isin: {"price": "<EUR>", "previous_close": "<EUR>" | None, "time": "<ISO>", "source": "…"}}.
A position without a quote is valued at Trade Republic's price from the snapshot (price_source
"trade_republic"); one without either counts as unpriced and is left out of the totals.
"""

from datetime import datetime
from decimal import ROUND_HALF_UP, Decimal

CENT = Decimal("0.01")
# Bonds are quoted in percent of the nominal amount (Trade Republic and Lang & Schwarz alike);
# their quantity is the nominal amount. Assumed also for the average buy-in: to be checked
# against the app once a bond is held.
PERCENT_QUOTED = {"bond"}


def _money(d):
    return None if d is None else str(d.quantize(CENT, rounding=ROUND_HALF_UP))


def _pct(part, whole):
    if part is None or not whole:
        return None
    return str((part / whole * 100).quantize(CENT, rounding=ROUND_HALF_UP))


def _hours(since, now):
    return round((now - datetime.fromisoformat(since)).total_seconds() / 3600, 1)


def value(snapshot, quotes, now):
    """The valuation as a dict of strings and numbers, ready for JSON. now: an aware datetime."""
    positions, unpriced = [], []
    total = cost_total = Decimal(0)
    day_total = day_base = Decimal(0)
    for p in snapshot["positions"]:
        qty = Decimal(p["quantity"])
        if p["type"] in PERCENT_QUOTED:
            qty = qty / 100
        cost = qty * Decimal(p["average_buy_in"])
        q = quotes.get(p["isin"]) or {}
        if q.get("price") is not None:
            price, source, ptime = Decimal(q["price"]), q.get("source", "quote"), q.get("time")
        elif p.get("tr_price") is not None:
            price, source, ptime = Decimal(p["tr_price"]), "trade_republic", p.get("tr_price_time")
        else:
            unpriced.append(p["isin"])
            continue
        val = qty * price
        day = None
        if q.get("price") is not None and q.get("previous_close") is not None:
            prev = qty * Decimal(q["previous_close"])
            day = val - prev
            day_total += day
            day_base += prev
        total += val
        cost_total += cost
        positions.append({
            "isin": p["isin"], "name": p["name"], "type": p["type"], "quantity": p["quantity"],
            "price": str(price), "price_source": source, "price_time": ptime,
            "value": val, "cost": cost, "gain": val - cost, "day_change": day,
        })
    positions.sort(key=lambda x: x["value"], reverse=True)
    by_type = {}
    for x in positions:
        by_type[x["type"] or "other"] = by_type.get(x["type"] or "other", Decimal(0)) + x["value"]
    for x in positions:
        x["weight_pct"] = _pct(x["value"], total)
        x["gain_pct"] = _pct(x["gain"], x["cost"])
        x["day_change_pct"] = _pct(x["day_change"], x["value"] - x["day_change"]) if x["day_change"] is not None else None
        for k in ("value", "cost", "gain", "day_change"):
            x[k] = _money(x[k])
    cash_eur = sum((Decimal(c["amount"]) for c in snapshot["cash"] if c["currency"] == "EUR"), Decimal(0))
    return {
        "as_of": now.isoformat(timespec="seconds"),
        "snapshot_at": snapshot["fetched_at"],
        "snapshot_age_hours": _hours(snapshot["fetched_at"], now),
        "total": {
            "value": _money(total), "cost": _money(cost_total), "gain": _money(total - cost_total),
            "gain_pct": _pct(total - cost_total, cost_total),
            "day_change": _money(day_total) if day_base else None,
            "day_change_pct": _pct(day_total, day_base),
        },
        "cash": snapshot["cash"],
        "cash_eur": _money(cash_eur),
        "total_with_cash": _money(total + cash_eur),
        "allocation": [{"type": t, "value": _money(v), "weight_pct": _pct(v, total)}
                       for t, v in sorted(by_type.items(), key=lambda kv: kv[1], reverse=True)],
        "positions": positions,
        "unpriced": unpriced,
        "from_trade_republic_price": [x["isin"] for x in positions if x["price_source"] == "trade_republic"],
    }
