"""The depot's figures: risk, comparison, stress, trend and projection. Pure: no network, no state, no
model; standard library only.

The basis is one series: the daily returns today's weights would have had. Days on which too little
of the depot existed are left out (history_returns). Method and reasons: README.md, "Analysis".

Projection (project): months drawn from that history as whole blocks of 21 trading days, so crashes,
fat tails and the positions' common moves stay as they were. The history's average return is taken
out, because it says little about the future, and replaced by an assumption: ECB deposit rate + beta
to the world market x equity premium. The width of the range is calibrated by what the same method
would have got right in the past (calibrate).
"""

import math
import random
from bisect import bisect_right
from datetime import date, timedelta

YEAR, MONTH = 252, 21
MIN_DAYS = 500
STALE_DAYS = 7
DEFAULTS = {"equity_premium": 0.045, "inflation": 0.02}
EPISODES = [  # name, start, end: how today's depot would have done
    ("Covid crash 2020", "2020-02-19", "2020-03-23"),
    ("Rate rises 2022", "2022-01-03", "2022-10-12"),
    ("Tariff shock 2025", "2025-02-19", "2025-04-08"),
]


def mean(xs):
    return sum(xs) / len(xs)


def stdev(xs):
    m = mean(xs)
    return math.sqrt(sum((x - m) ** 2 for x in xs) / max(1, len(xs) - 1))


def quantile(sorted_xs, q):
    """Linear interpolation on sorted values."""
    i = q * (len(sorted_xs) - 1)
    lo = int(i)
    hi = min(lo + 1, len(sorted_xs) - 1)
    return sorted_xs[lo] + (sorted_xs[hi] - sorted_xs[lo]) * (i - lo)


def beta(ys, xs):
    """Slope of ys on xs, and their correlation; (None, None) without enough data."""
    if len(xs) < 60:
        return None, None
    mx, my = mean(xs), mean(ys)
    sxx = sum((x - mx) ** 2 for x in xs)
    syy = sum((y - my) ** 2 for y in ys)
    sxy = sum((x - mx) * (y - my) for x, y in zip(xs, ys, strict=True))
    if sxx <= 0 or syy <= 0:
        return None, None
    return sxy / sxx, sxy / math.sqrt(sxx * syy)


class Series:
    """Closes by day with the last known value for days in between."""

    def __init__(self, closes):
        self.days = sorted(closes)
        self.closes = [closes[d] for d in self.days]

    def at(self, day, stale=STALE_DAYS):
        i = bisect_right(self.days, day) - 1
        if i < 0:
            return None
        if (date.fromisoformat(day) - date.fromisoformat(self.days[i])).days > stale:
            return None
        return self.closes[i]

    def change(self, start, end):
        a, b = self.at(start), self.at(end)
        return b / a - 1 if a and b else None


def returns_on(series, days):
    """{day: return since the previous day in days}. A jump by more than 60 % down or 150 % up is
    taken for a split or bad data, not for a return."""
    out, before = {}, None
    for d in days:
        now = series.at(d)
        if now is not None and before is not None and -0.6 < now / before - 1 < 1.5:
            out[d] = now / before - 1
        before = now
    return out


def history_returns(prices, weights, calendar):
    """(days, returns, info): the daily returns of today's weights. A day counts if the positions that
    have a return cover the threshold: the highest of 95, 90 … 50 % that leaves MIN_DAYS days;
    the weights are then spread over them."""
    by = {i: returns_on(Series(prices[i]), calendar) for i in weights if prices.get(i)}
    daily = []
    for d in calendar:
        have = [(weights[i], r[d]) for i, r in by.items() if d in r]
        cover = sum(w for w, _ in have)
        if cover > 0:
            daily.append((d, cover, sum(w * r for w, r in have) / cover))
    for pct in range(95, 45, -5):
        rows = [x for x in daily if x[1] >= pct / 100]
        if len(rows) >= MIN_DAYS:
            return [x[0] for x in rows], [x[2] for x in rows], {"since": rows[0][0], "covers_pct": pct}
    return [], [], {"since": None, "covers_pct": 0}


def ewma_vol(returns, decay=0.94):
    """The volatility now: recent days count more."""
    var = mean([r * r for r in returns[:60]])
    for r in returns[60:]:
        var = decay * var + (1 - decay) * r * r
    return math.sqrt(var)


def vol_ratio(returns):
    return min(2.0, max(0.5, ewma_vol(returns) / max(1e-9, stdev(returns))))


def blocks(returns, size):
    """The demeaned log return of every block of `size` days, overlapping."""
    logs = [math.log1p(r) for r in returns]
    sums, total = [0.0], 0.0
    for x in logs:
        total += x
        sums.append(total)
    out = [sums[i + size] - sums[i] for i in range(len(logs) - size + 1)]
    m = mean(out)
    return [x - m for x in out]


def drift(annual, sample, size):
    """The log drift per block that makes the expected (arithmetic) return `annual`."""
    return math.log1p(annual) * size / YEAR - math.log(mean([math.exp(x) for x in sample]))


def calibrate(returns, annual, train=MIN_DAYS, horizon=MONTH):
    """What the projection would have said at the end of each past month, from the days before only.
    For each month: the width factor its 80 % range needed to contain what came. The 80 % quantile
    of those is the factor to use now; "hit" counts months inside the range when each used only
    the factor known by then, and is None below 12 such months: 2 of 4 says nothing."""
    needed, hits, raw = [], [], 0
    for end in range(train, len(returns) - horizon + 1, horizon):
        past = returns[max(0, end - 2000):end]
        ratio = vol_ratio(past)
        sample = [x * ratio for x in blocks(past, horizon)]
        centre = drift(annual, sample, horizon)
        sample.sort()
        off = sum(math.log1p(r) for r in returns[end:end + horizon]) - centre
        edge = quantile(sample, 0.9) if off > 0 else quantile(sample, 0.1)
        need = off / edge if edge else 1.0
        if len(needed) >= 24:
            hits.append(need <= _width(needed))
        raw += need <= 1
        needed.append(need)
    n = len(needed)
    return {"width": round(_width(needed), 2), "months_tested": n,
            "range_80_hit_pct": round(100 * sum(hits) / len(hits)) if len(hits) >= 12 else None,
            "uncalibrated_hit_pct": round(100 * raw / n) if n else None}


def _width(needed):
    return min(1.6, max(0.7, quantile(sorted(needed), 0.8))) if len(needed) >= 24 else 1.0


def expected_return(beta_world, cash_rate, premium):
    """The assumption for a year: cash rate + beta x equity premium (beta between 0 and 2)."""
    return cash_rate + min(2.0, max(0.0, beta_world if beta_world is not None else 1.0)) * premium


def simulate(returns, annual, steps, size=MONTH, start=1.0, saving=0.0, width=1.0, ratio=1.0, paths=4000, seed=1):
    """`paths` final values at each step count in `steps` (sorted), as sorted lists. The current
    volatility (ratio) fades over about three months. saving is added after each step."""
    base = [x * width for x in blocks(returns, size)]
    rng = random.Random(seed)
    values, out = [start] * paths, {}
    for step in range(1, steps[-1] + 1):
        scale = 1 + (ratio - 1) * 0.5 ** ((step - 1) * size / MONTH)
        sample = [x * scale for x in base] if abs(scale - 1) > 0.01 else base
        mu = drift(annual, sample, size)
        growth = [math.exp(x + mu) for x in sample]
        values = [v * g + saving for v, g in zip(values, rng.choices(growth, k=paths), strict=True)]
        if step in steps:
            out[step] = sorted(values)
    return out


def share_above(sorted_values, limit):
    return 1 - bisect_right(sorted_values, limit) / len(sorted_values)


def project(returns, annual, start, saving, months, calibration, inflation):
    """The depot's value after 1, 3, 6, 12 … months: a range, not a prediction."""
    steps = sorted({m for m in (1, 3, 6, 12, 36, 60, 120, 240, 360) if m < months} | {months})
    sims = simulate(returns, annual, steps, start=start, saving=saving, width=calibration["width"],
                    ratio=vol_ratio(returns))
    rows = []
    for m in steps:
        v, paid = sims[m], start + saving * m
        rows.append({"months": m, "paid_in": round(paid), "unlucky_10pct": round(quantile(v, 0.1)),
                     "middle": round(quantile(v, 0.5)), "lucky_10pct": round(quantile(v, 0.9)),
                     "middle_in_todays_money": round(quantile(v, 0.5) / (1 + inflation) ** (m / 12)),
                     "chance_of_loss_pct": round(100 * (1 - share_above(v, paid)))})
    return rows


def drawdown(returns):
    """The worst fall from a high, and the present distance to the high."""
    value = high = 1.0
    worst = 0.0
    for r in returns:
        value *= 1 + r
        high = max(high, value)
        worst = min(worst, value / high - 1)
    return worst, value / high - 1


def risk(days, returns):
    """Volatility, drawdown, and the loss of a bad day and a bad month."""
    month = sorted(math.exp(x) - 1 for x in
                   (sum(math.log1p(r) for r in returns[i:i + MONTH]) for i in range(len(returns) - MONTH + 1)))
    worst, now = drawdown(returns)
    day = sorted(returns)
    tail = day[:max(1, len(day) // 20)]
    return {"volatility_year_pct": _pct(stdev(returns) * math.sqrt(YEAR)),
            "volatility_now_pct": _pct(ewma_vol(returns) * math.sqrt(YEAR)),
            "worst_fall_pct": _pct(worst), "below_high_now_pct": _pct(now),
            "bad_day_pct": _pct(quantile(day, 0.05)), "average_of_bad_days_pct": _pct(mean(tail)),
            "bad_month_pct": _pct(quantile(month, 0.05)), "from": days[0], "to": days[-1]}


def _pct(x):
    return None if x is None else round(100 * x, 1)


def paired(days, returns, other):
    """The two return lists on their common days."""
    both = [(r, other[d]) for d, r in zip(days, returns, strict=True) if d in other]
    return [a for a, _ in both], [b for _, b in both]


def weekly(days, returns):
    """{week's last day: return}, for comparisons with series of another time of day."""
    out, week, value = {}, None, 1.0
    for d, r in zip(days, returns, strict=True):
        w = date.fromisoformat(d).isocalendar()[:2]
        if week is not None and w != week[0]:
            out[week[1]] = value - 1
            value = 1.0
        value *= 1 + r
        week = (w, d)
    if week:
        out[week[1]] = value - 1
    return out


def rate_sensitivity(days, returns, yields):
    """The depot's typical change in a week in which the yield rises by 0.1 points."""
    week = weekly(days[-3 * YEAR:], returns[-3 * YEAR:])
    s, ends = Series(yields), sorted(week)
    xs, ys = [], []
    for a, b in zip(ends, ends[1:], strict=False):
        ya, yb = s.at(a), s.at(b)
        if ya is not None and yb is not None:
            xs.append(yb - ya)
            ys.append(week[b])
    slope, corr = beta(ys, xs)
    if slope is None:
        return None
    return {"per_0.1_points_pct": round(slope * 10, 2), "correlation": round(corr, 2)}


def comparison(days, returns, benchmarks):
    """Returns over 1, 3, 12 and 36 months: today's weights against the benchmarks."""
    out = {}
    end = date.fromisoformat(days[-1])
    spans = {"1m": 30, "3m": 91, "1y": 365, "3y": 1096}
    for label, back in spans.items():
        start = (end - timedelta(days=back)).isoformat()
        if days[0] > start:
            continue
        value = 1.0
        for d, r in zip(days, returns, strict=True):
            if d > start:
                value *= 1 + r
        out.setdefault("depot_at_todays_weights", {})[label] = _pct(value - 1)
        for name, closes in benchmarks.items():
            change = Series(closes).change(start, days[-1]) if closes else None
            if change is not None:
                out.setdefault(name, {})[label] = _pct(change)
    return out


def stress(prices, weights, betas, world):
    """What today's depot would have done in past crises; a position that did not exist yet moves by
    its beta with the world market. Plus a plain world market -20 %."""
    out, w = [], Series(world)
    for name, start, end in EPISODES:
        market = w.change(start, end)
        if market is None:
            continue
        total = estimated = 0.0
        for isin, weight in weights.items():
            change = Series(prices[isin]).change(start, end) if prices.get(isin) else None
            if change is None:
                change = max(-1.0, betas.get(isin, 1.0) * market)
                estimated += weight
            total += weight * change
        out.append({"event": name, "depot_pct": _pct(total), "world_pct": _pct(market),
                    "estimated_share_pct": round(100 * estimated)})
    b = sum(weight * betas.get(isin, 1.0) for isin, weight in weights.items())
    out.append({"event": "World market -20 %", "depot_pct": _pct(-0.2 * b), "world_pct": -20.0,
                "estimated_share_pct": 100})
    return out


def trend(closes):
    """Facts on one price series: distance to the 200-day average and the year's high, 12-month
    momentum without the last month. None with less than 200 days."""
    c = [closes[d] for d in sorted(closes)]
    if len(c) < 200:
        return None
    average = mean(c[-200:])
    return {"vs_200_day_average_pct": _pct(c[-1] / average - 1),
            "below_year_high_pct": _pct(c[-1] / max(c[-YEAR:]) - 1),
            "momentum_12_1_pct": _pct(c[-MONTH] / c[-YEAR] - 1) if len(c) >= YEAR else None}


def analyse(prices, weights, benchmarks, yields, cash_rate, assumptions=None):
    """Everything but the projection in EUR, which needs amounts (project). prices: {isin: closes},
    weights: {isin: share}, benchmarks: {name: closes} with "world"; yields: 10-year yields;
    cash_rate as a fraction. Returns (result for the tools, basis for project) or (None, None)."""
    a = {**DEFAULTS, **(assumptions or {})}
    world = benchmarks.get("world") or {}
    calendar = [d for d in sorted(world) if date.fromisoformat(d).weekday() < 5]
    days, returns, info = history_returns(prices, weights, calendar)
    if not days:
        return None, None
    market = returns_on(Series(world), calendar)
    recent = slice(-3 * YEAR, None)
    b, corr = beta(*paired(days[recent], returns[recent], market))
    var = stdev(returns[recent]) ** 2
    depot = dict(zip(days[recent], returns[recent], strict=True))
    betas, positions = {}, {}
    for isin, weight in weights.items():
        if not prices.get(isin):
            continue
        own = returns_on(Series(prices[isin]), calendar[-3 * YEAR:])
        bi, _ = beta(*paired(list(own), list(own.values()), market))
        if bi is not None:
            betas[isin] = bi
        ys, xs = paired(list(own), list(own.values()), depot)
        slope, _ = beta(ys, xs)
        positions[isin] = {"beta_world": None if bi is None else round(bi, 2),
                           "share_of_risk_pct": None if slope is None or not var else round(100 * weight * slope),
                           "trend": trend(prices[isin])}
    annual = expected_return(b, cash_rate, a["equity_premium"])
    calibration = calibrate(returns, annual)
    correlations = {"world": corr}
    for name in ("gold", "us_bonds"):
        if benchmarks.get(name):
            correlations[name] = beta(*paired(days[recent], returns[recent],
                                              returns_on(Series(benchmarks[name]), calendar)))[1]
    result = {
        "history": info, "risk": risk(days, returns), "beta_world": None if b is None else round(b, 2),
        "correlation": {k: round(v, 2) for k, v in correlations.items() if v is not None},
        "yield_sensitivity": rate_sensitivity(days, returns, yields) if yields else None,
        "comparison_pct": comparison(days, returns, benchmarks),
        "stress": stress(prices, weights, betas, world), "positions": positions,
        "assumptions": {"expected_return_year_pct": _pct(annual), "cash_rate_pct": _pct(cash_rate),
                        "equity_premium_pct": _pct(a["equity_premium"]), "inflation_pct": _pct(a["inflation"])},
        "calibration": calibration,
    }
    return result, {"returns": returns, "annual": annual, "calibration": calibration, "inflation": a["inflation"]}


def forecast(basis, horizon):
    """One forecast to be checked later: the range (10/50/90 %) and the chance of a rise over
    `horizon` trading days."""
    v = simulate(basis["returns"], basis["annual"], [1], size=horizon, width=basis["calibration"]["width"],
                 ratio=vol_ratio(basis["returns"]))[1]
    return {"low": quantile(v, 0.1) - 1, "mid": quantile(v, 0.5) - 1, "high": quantile(v, 0.9) - 1,
            "p_up": share_above(v, 1.0)}


def outcome(prices, weights, start, end):
    """What the weights of `start` made until `end`, or None if under 90 % of them has prices."""
    total = cover = 0.0
    for isin, w in weights.items():
        change = Series(prices[isin]).change(start, end) if prices.get(isin) else None
        if change is not None:
            total += w * change
            cover += w
    return total / cover if cover >= 0.9 * sum(weights.values()) and cover > 0 else None


def track_record(rows):
    """How the resolved forecasts did, per source and horizon. brier: 0 is perfect, 0.25 is a coin
    toss; range_80_hit_pct should be near 80."""
    out = []
    for source, horizon in sorted({(r["source"], r["horizon"]) for r in rows}):
        rs = [r for r in rows if (r["source"], r["horizon"]) == (source, horizon)]
        ranged = [r for r in rs if r["low"] is not None]
        out.append({
            "source": source, "trading_days": horizon, "checked": len(rs),
            "brier": round(mean([(r["p_up"] - (r["actual"] > 0)) ** 2 for r in rs]), 3),
            "range_80_hit_pct": round(100 * mean([r["low"] <= r["actual"] <= r["high"] for r in ranged])) if ranged else None})
    return out
