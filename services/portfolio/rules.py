"""Rules on the valued depot (#53, step 5): facts worth a word to the user, as hints for the
assistant's initiative (notify.py; the assistant weighs them and tells them when it helps).

Generic until the user's strategy exists (#54: target allocation, cash buffer, risk): no buy or sell
advice here, only what changed or stands out. Each hint has a key that names the matter once
(a move on one trading day, a risk in one month), so it is reported once.

  depot_move  a position moved at least MOVE_PCT today (crypto CRYPTO_MOVE_PCT), if it is at least
              MIN_WEIGHT_PCT of the depot
  depot_day   the whole depot moved at least DAY_PCT today
  depot_risk  a single stock or crypto is more than CONCENTRATION_PCT of the depot, or LOSS_PCT
              or more below its buy-in (monthly)

The thresholds can be changed in rules.json in the state dir ({"move_pct": 4, ...}).
"""

import json
import logging
from dataclasses import dataclass
from datetime import datetime
from decimal import Decimal
from pathlib import Path
from zoneinfo import ZoneInfo

log = logging.getLogger("portfolio.rules")

BERLIN = ZoneInfo("Europe/Berlin")
DEFAULTS = {
    "move_pct": 5, "crypto_move_pct": 10, "min_weight_pct": 1, "day_pct": 3,
    "concentration_pct": 20, "loss_pct": 30, "max_snapshot_age_hours": 72,
}
SINGLE = {"stock", "crypto"}  # a fund or ETF spreads its risk itself


@dataclass(frozen=True)
class Hint:
    key: str
    kind: str
    text: str
    hours: int  # how long it matters


def load(path, defaults=None):
    """The thresholds: defaults (DEFAULTS), overridden by a JSON file with known keys and numbers."""
    defaults = DEFAULTS if defaults is None else defaults
    limits = dict(defaults)
    try:
        given = json.loads(Path(path).read_text(encoding="utf-8"))
    except OSError:
        return limits
    except ValueError:
        log.warning("%s is not JSON: the defaults apply", Path(path).name)
        return limits
    for k, v in (given if isinstance(given, dict) else {}).items():
        if k in defaults and isinstance(v, (int, float)) and not isinstance(v, bool) and v > 0:
            limits[k] = v
    return limits


def _d(s):
    return None if s is None else Decimal(s)


def _signed(pct):
    return f"{'+' if pct > 0 else ''}{pct} %"


def _day_of(iso, now):
    """The trading day a quote belongs to (Berlin): a Friday's move is not news on Saturday."""
    try:
        return datetime.fromisoformat(iso).astimezone(BERLIN).date().isoformat()
    except (TypeError, ValueError):
        return now.astimezone(BERLIN).date().isoformat()


def check(v, now, limits=None):
    """The hints for a valuation (valuation.value). now: an aware datetime."""
    lim = limits or DEFAULTS
    if v["snapshot_age_hours"] > lim["max_snapshot_age_hours"]:
        return []  # the holdings are too old to say anything about them
    hints = []
    month = now.astimezone(BERLIN).strftime("%Y-%m")
    for p in v["positions"]:
        weight, day_pct, gain_pct = _d(p["weight_pct"]), _d(p["day_change_pct"]), _d(p["gain_pct"])
        name = f"{p['name']} ({p['isin']})"
        where = f"now {p['value']} EUR, {p['weight_pct']} % of the depot, {_signed(gain_pct)} since purchase" \
            if gain_pct is not None else f"now {p['value']} EUR, {p['weight_pct']} % of the depot"
        threshold = lim["crypto_move_pct"] if p["type"] == "crypto" else lim["move_pct"]
        if day_pct is not None and weight is not None and weight >= Decimal(str(lim["min_weight_pct"])) \
                and abs(day_pct) >= Decimal(str(threshold)):
            day = _day_of(p.get("price_time"), now)
            hints.append(Hint(f"move:{p['isin']}:{day}", "depot_move",
                              f"Depot: {name} {_signed(day_pct)} today ({p['day_change']} EUR); {where}.", 12))
        if p["type"] in SINGLE and weight is not None and weight > Decimal(str(lim["concentration_pct"])):
            hints.append(Hint(f"weight:{p['isin']}:{month}", "depot_risk",
                              f"Depot: {name} alone is {p['weight_pct']} % of the depot (a single "
                              f"{p['type']}); {where}.", 72))
        if p["type"] in SINGLE and gain_pct is not None and gain_pct <= -Decimal(str(lim["loss_pct"])):
            hints.append(Hint(f"loss:{p['isin']}:{month}", "depot_risk",
                              f"Depot: {name} is {_signed(gain_pct)} below its buy-in; {where}.", 72))
    total_pct = _d(v["total"]["day_change_pct"])
    if total_pct is not None and abs(total_pct) >= Decimal(str(lim["day_pct"])):
        # the day of the newest quote: after midnight the same move is not a new one
        day = max((_day_of(p.get("price_time"), now) for p in v["positions"] if p["day_change_pct"] is not None),
                  default=now.astimezone(BERLIN).date().isoformat())
        hints.append(Hint(f"day:{day}", "depot_day",
                          f"Depot: the whole depot {_signed(total_pct)} today ({v['total']['day_change']} EUR), "
                          f"now {v['total']['value']} EUR.", 12))
    return hints
