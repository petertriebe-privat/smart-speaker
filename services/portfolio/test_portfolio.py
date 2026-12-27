"""Offline tests of snapshot, valuation, quotes and the server (#53). The quote sources are faked
with the shapes Lang & Schwarz and CoinGecko answered on 2026-12-04. No network, no account.
Run: python -m unittest -v test_portfolio
"""
import asyncio
import json
import os
import sys
import tempfile
import threading
import unittest
from datetime import datetime, timedelta, timezone

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
_tmp = tempfile.TemporaryDirectory()
os.environ.update(STATE_DIR=_tmp.name, PORTFOLIO_PUSH_TOKEN="push-t", PORTFOLIO_READ_TOKEN="read-t")

import notify  # noqa: E402
import quotes  # noqa: E402
import rules  # noqa: E402
import server  # noqa: E402
import snapshot  # noqa: E402
import valuation  # noqa: E402

ETF, STOCK, BTC, BOND = "IE00B4L5Y983", "US0378331005", "XF000BTC0017", "DE0001102580"
T0 = datetime(2026, 12, 3, 14, 0, tzinfo=timezone.utc)  # a Thursday, market open


def holdings(fetched_at=T0):
    return {
        "fetched_at": fetched_at.timestamp(),
        "positions": [
            {"isin": ETF, "quantity": "10", "average_buy_in": "100", "name": "World ETF", "type": "fund",
             "exchanges": ["LSX"], "price": "130", "price_time": int(fetched_at.timestamp() * 1000)},
            {"isin": STOCK, "quantity": "2", "average_buy_in": "150", "name": "Apple", "type": "stock",
             "exchanges": ["LSX"], "price": "200", "price_time": int(fetched_at.timestamp() * 1000)},
            {"isin": BTC, "quantity": "0.01", "average_buy_in": "40000", "name": "Bitcoin", "type": "crypto",
             "exchanges": ["BHS"], "price": "44000", "price_time": None},
        ],
        "cash": [{"amount": "1234.56", "currency": "EUR"}],
    }


class FakeSources:
    """get_json for quotes.Quotes: L&S search and chart, CoinGecko search and price."""

    def __init__(self):
        self.calls = []
        self.ls_prices = {"44039": (130.5, 129.0), "41780": (202.0, 198.0)}
        self.fail = set()

    async def __call__(self, url, params=None):
        self.calls.append((url, dict(params or {})))
        if url in self.fail:
            raise OSError("down")
        if url == quotes.LS_SEARCH:
            ids = {ETF: 44039, STOCK: 41780}
            isin = params["q"]
            return [{"id": ids[isin], "instrumentId": ids[isin], "isin": isin}] if isin in ids else []
        if url == quotes.LS_CHART:
            last, prev = self.ls_prices[params["instrumentId"]]
            return {"info": {"isin": "x", "plotlines": [{"id": "previousDay", "value": prev}]},
                    "series": {"intraday": {"data": [[1796367600000, last - 1], [1796425260000, last]]},
                               "history": {"data": [[1796421660000, last]]}}}
        if url == quotes.CG_SEARCH:
            return {"coins": [{"id": "bitcoin-fake", "symbol": "BTC", "market_cap_rank": 900},
                              {"id": "bitcoin", "symbol": "BTC", "market_cap_rank": 1},
                              {"id": "other", "symbol": "XBT", "market_cap_rank": 2}]}
        if url == quotes.CG_PRICE:
            return {"bitcoin": {"eur": 44434, "eur_24h_change": 10.0, "last_updated_at": 1796422902}}
        raise AssertionError(url)


def run(coro):
    return asyncio.run(coro)


class SnapshotTest(unittest.TestCase):
    def test_make_and_validate(self):
        s = snapshot.make(holdings())
        self.assertEqual(s["fetched_at"], "2026-12-03T14:00:00+00:00")
        self.assertEqual(s["positions"][0]["tr_price_time"], "2026-12-03T14:00:00+00:00")
        self.assertIsNone(s["positions"][2]["tr_price_time"])
        self.assertEqual(set(s["positions"][0]), {"isin", "name", "type", "quantity", "average_buy_in",
                                                  "tr_price", "tr_price_time"})

    def test_refuses_bad_input(self):
        good = snapshot.make(holdings())
        bad = [
            dict(good, version=2),
            dict(good, positions="x"),
            dict(good, positions=[dict(good["positions"][0], isin="DE000")]),
            dict(good, positions=[good["positions"][0], good["positions"][0]]),
            dict(good, positions=[dict(good["positions"][0], quantity="-1")]),
            dict(good, positions=[dict(good["positions"][0], quantity="NaN")]),
            dict(good, positions=[dict(good["positions"][0], quantity="1e")]),
            dict(good, fetched_at="2026-12-03T14:00:00"),
            dict(good, cash=[{"amount": "1", "currency": "euro"}]),
            dict(good, positions=[good["positions"][0]] * 501),
        ]
        for b in bad:
            with self.assertRaises(snapshot.SnapshotError):
                snapshot.validate(b)

    def test_drops_unknown_fields_and_control_characters(self):
        s = snapshot.make(holdings())
        s["accountNumber"] = "123"
        s["positions"][0]["secret"] = "x"
        s["positions"][0]["name"] = "World\x1b[31m ETF\n"
        v = snapshot.validate(s)
        self.assertNotIn("accountNumber", v)
        self.assertNotIn("secret", v["positions"][0])
        self.assertEqual(v["positions"][0]["name"], "World[31m ETF")

    def test_store(self):
        with tempfile.TemporaryDirectory() as d:
            st = snapshot.Store(d)
            self.assertIsNone(st.latest())
            st.save(snapshot.make(holdings()))
            st.save(snapshot.make(holdings(T0 + timedelta(hours=1))))
            self.assertEqual(st.latest()["fetched_at"], "2026-12-03T15:00:00+00:00")
            self.assertEqual(len(st.all()), 2)
            with self.assertRaises(snapshot.SnapshotError):
                st.save(snapshot.make(holdings()))  # older than the stored one
            if os.name == "posix":
                self.assertEqual(st.latest_file.stat().st_mode & 0o777, 0o600)


class ValuationTest(unittest.TestCase):
    def test_values(self):
        s = snapshot.make(holdings())
        q = {ETF: {"price": "130.5", "previous_close": "129", "time": "t", "source": "lang_schwarz"}}
        v = valuation.value(s, q, T0 + timedelta(hours=2))
        by = {p["isin"]: p for p in v["positions"]}
        self.assertEqual(by[ETF]["value"], "1305.00")
        self.assertEqual(by[ETF]["gain"], "305.00")
        self.assertEqual(by[ETF]["gain_pct"], "30.50")
        self.assertEqual(by[ETF]["day_change"], "15.00")
        self.assertEqual(by[ETF]["day_change_pct"], "1.16")
        self.assertEqual(by[STOCK]["price_source"], "trade_republic")  # no quote: Trade Republic's price
        self.assertIsNone(by[STOCK]["day_change"])
        self.assertEqual(by[BTC]["value"], "440.00")
        self.assertEqual(v["total"]["value"], "2145.00")
        self.assertEqual(v["total"]["cost"], "1700.00")
        self.assertEqual(v["total"]["gain_pct"], "26.18")
        self.assertEqual(v["total"]["day_change"], "15.00")  # only positions with a previous close
        self.assertEqual(v["total"]["day_change_pct"], "1.16")
        self.assertEqual(v["cash_eur"], "1234.56")
        self.assertEqual(v["total_with_cash"], "3379.56")
        self.assertEqual(v["snapshot_age_hours"], 2.0)
        self.assertEqual([a["type"] for a in v["allocation"]], ["fund", "crypto", "stock"])
        self.assertEqual(sum(float(p["weight_pct"]) for p in v["positions"]), 100.0)
        self.assertEqual(v["positions"][0]["isin"], ETF)  # largest first
        self.assertEqual(sorted(v["from_trade_republic_price"]), [STOCK, BTC])

    def test_unpriced_and_empty(self):
        h = holdings()
        h["positions"][1]["price"] = None
        v = valuation.value(snapshot.make(h), {}, T0)
        self.assertEqual(v["unpriced"], [STOCK])
        self.assertEqual(v["total"]["value"], "1740.00")
        e = dict(holdings(), positions=[])
        v = valuation.value(snapshot.make(e), {}, T0)
        self.assertEqual(v["total"]["value"], "0.00")
        self.assertIsNone(v["total"]["gain_pct"])
        self.assertIsNone(v["total"]["day_change"])

    def test_bond_in_percent(self):
        h = holdings()
        h["positions"] = [{"isin": BOND, "quantity": "1000", "average_buy_in": "98.5", "name": "Bund",
                           "type": "bond", "price": "99.2", "price_time": None}]
        v = valuation.value(snapshot.make(h), {}, T0)
        self.assertEqual(v["positions"][0]["value"], "992.00")
        self.assertEqual(v["positions"][0]["cost"], "985.00")


class QuotesTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.now = T0 + timedelta(minutes=5)
        self.src = FakeSources()
        self.q = quotes.Quotes(self.tmp.name, get_json=self.src, now=lambda: self.now, pause=0)
        self.snap = snapshot.make(holdings())

    def tearDown(self):
        self.tmp.cleanup()

    def test_crypto_symbol(self):
        self.assertEqual(quotes.crypto_symbol("XF000BTC0017", "crypto"), "BTC")
        self.assertEqual(quotes.crypto_symbol("XF000ETH0019", ""), "ETH")
        self.assertIsNone(quotes.crypto_symbol(ETF, "fund"))
        self.assertEqual(quotes.crypto_symbol("DE000A27Z304", "crypto"), "")

    def test_map_refresh_check(self):
        run(self.q.map(self.snap))
        m = self.q.mapping
        self.assertEqual((m[ETF]["source"], m[ETF]["id"]), ("lang_schwarz", "44039"))
        self.assertEqual((m[BTC]["source"], m[BTC]["id"]), ("coingecko", "bitcoin"))  # highest ranked BTC
        usable = run(self.q.refresh(self.snap))
        self.assertEqual(usable[ETF], {"price": "130.5", "previous_close": "129", "time": "2026-12-04T23:01:00+00:00",
                                       "source": "lang_schwarz"})
        self.assertEqual(usable[BTC]["price"], "44434")
        self.assertEqual(usable[BTC]["previous_close"], "40394.5455")
        self.assertEqual(self.q.check(self.snap), [ETF, STOCK, BTC])  # new -> ok
        self.assertEqual({i: s["status"] for i, s in self.q.status(self.snap).items()},
                         {ETF: "ok", STOCK: "ok", BTC: "ok"})
        # persisted
        again = quotes.Quotes(self.tmp.name, get_json=self.src, now=lambda: self.now, pause=0)
        self.assertEqual(again.usable(self.snap), usable)

    def test_mapping_is_not_repeated(self):
        run(self.q.map(self.snap))
        n = len(self.src.calls)
        run(self.q.map(self.snap))
        self.assertEqual(len(self.src.calls), n)

    def test_mismatch_is_not_used(self):
        self.src.ls_prices["41780"] = (20.2, 19.8)  # e.g. a wrong instrument or unit: 10x off
        run(self.q.map(self.snap))
        run(self.q.refresh(self.snap))
        self.assertEqual(self.q.check(self.snap), [ETF, STOCK, BTC])
        self.assertEqual(self.q.mapping[STOCK]["status"], "mismatch")
        self.assertNotIn(STOCK, self.q.usable(self.snap))
        v = valuation.value(self.snap, self.q.usable(self.snap), self.now)
        self.assertEqual({p["isin"]: p["price_source"] for p in v["positions"]}[STOCK], "trade_republic")

    def test_no_check_against_an_old_snapshot(self):
        run(self.q.map(self.snap))
        run(self.q.refresh(self.snap))
        self.now = T0 + timedelta(hours=3)
        self.assertEqual(self.q.check(self.snap), [])

    def test_unmapped_retried_after_a_day(self):
        h = holdings()
        h["positions"].append({"isin": "DE000A0Z2ZZ5", "quantity": "1", "average_buy_in": "1", "name": "x",
                               "type": "stock", "price": "1", "price_time": None})
        s = snapshot.make(h)
        run(self.q.map(s))
        self.assertEqual(self.q.mapping["DE000A0Z2ZZ5"]["status"], "unmapped")
        n = len(self.src.calls)
        run(self.q.map(s))
        self.assertEqual(len(self.src.calls), n)
        self.now += timedelta(days=1, minutes=1)
        run(self.q.map(s))
        self.assertEqual(len(self.src.calls), n + 1)

    def test_source_down_keeps_last_quote(self):
        run(self.q.map(self.snap))
        run(self.q.refresh(self.snap))
        self.src.fail.add(quotes.LS_CHART)
        self.src.fail.add(quotes.CG_PRICE)
        usable = run(self.q.refresh(self.snap))
        self.assertEqual(usable[ETF]["price"], "130.5")
        self.assertEqual(usable[BTC]["price"], "44434")

    def test_crypto_only(self):
        run(self.q.map(self.snap))
        self.src.calls.clear()
        run(self.q.refresh(self.snap, crypto_only=True))
        self.assertEqual([u for u, _ in self.src.calls], [quotes.CG_PRICE])

    def test_parse_ls_chart_fallbacks(self):
        self.assertIsNone(quotes.parse_ls_chart({}))
        self.assertIsNone(quotes.parse_ls_chart({"series": {"intraday": {"data": [[1, "x"]]}}}))
        q = quotes.parse_ls_chart({"series": {"intraday": {"data": []}, "history": {"data": [[1796421660000, 12.5]]}}})
        self.assertEqual((q["price"], q["previous_close"]), ("12.5", None))


class FakeHints:
    def __init__(self, sent):
        self.sent = sent

    async def hint(self, key, kind, text, urgent=False, hours=24):
        self.sent.append((key, kind, urgent))


class NotifyTest(unittest.TestCase):
    def test_home_assistant_call(self):
        calls = []

        async def post(url, token, body):
            calls.append((url, token, body))

        ha = notify.HomeAssistant("http://ha.local:8123/", "tok", post=post)
        run(ha.hint("k", "login", "text", urgent=True))
        self.assertEqual(calls, [("http://ha.local:8123/api/services/script/turn_on", "tok", {
            "entity_id": "script.depot_hinweis",
            "variables": {"key": "k", "kind": "login", "text": "text", "urgent": True, "hours": 24}})])

    def test_repeat_and_failure(self):
        sent, now = [], [T0]
        with tempfile.TemporaryDirectory() as d:
            n = notify.Notifier(os.path.join(d, "sent.json"), FakeHints(sent), lambda: now[0])
            self.assertTrue(run(n.send("k", "x", "t")))
            self.assertFalse(run(n.send("k", "x", "t")))  # within REPEAT_AFTER
            now[0] += notify.REPEAT_AFTER
            self.assertTrue(run(n.send("k", "x", "t")))
            n.forget("k")
            self.assertTrue(run(n.send("k", "x", "t")))
            self.assertEqual(len(sent), 3)

            class Down:
                async def hint(self, *a, **k):
                    raise OSError("unreachable")
            broken = notify.Notifier(os.path.join(d, "b.json"), Down(), lambda: now[0])
            self.assertFalse(run(broken.send("k", "x", "t")))
            self.assertFalse(run(notify.Notifier(os.path.join(d, "c.json"), None, lambda: now[0]).send("k", "x", "t")))


def valued(positions, total_day_pct="0.50", age=1.0):
    """A valuation shaped like valuation.value, for the rules."""
    return {"snapshot_age_hours": age, "positions": positions,
            "total": {"value": "10000.00", "day_change": "50.00", "day_change_pct": total_day_pct}}


def pos(isin, type_="stock", weight="10.00", day="0.50", gain="5.00", time_="2026-12-03T14:00:00+00:00"):
    return {"isin": isin, "name": "N " + isin[:4], "type": type_, "value": "1000.00", "weight_pct": weight,
            "day_change_pct": day, "day_change": "5.00", "gain_pct": gain, "price_time": time_}


class RulesTest(unittest.TestCase):
    def keys(self, v, now=T0, limits=None):
        return sorted((h.key, h.kind) for h in rules.check(v, now, limits))

    def test_quiet_depot(self):
        self.assertEqual(self.keys(valued([pos(ETF, "fund"), pos(STOCK)])), [])

    def test_moves(self):
        v = valued([pos(ETF, "fund", day="-5.20"), pos(STOCK, day="4.99"), pos(BTC, "crypto", day="9.00"),
                    pos("US5949181045", day="7.00", weight="0.50")], total_day_pct="-3.10")
        self.assertEqual(self.keys(v), [("day:2026-12-03", "depot_day"), (f"move:{ETF}:2026-12-03", "depot_move")])
        v = valued([pos(BTC, "crypto", day="-10.00")])
        h = rules.check(v, T0)[0]
        self.assertEqual((h.kind, h.hours), ("depot_move", 12))
        self.assertIn("-10.00 % today", h.text)

    def test_friday_move_keeps_its_day(self):
        saturday = datetime(2026, 12, 5, 10, 0, tzinfo=timezone.utc)
        v = valued([pos(STOCK, day="6.00", time_="2026-12-04T21:59:00+00:00")])
        self.assertEqual(self.keys(v, saturday), [(f"move:{STOCK}:2026-12-04", "depot_move")])

    def test_risks(self):
        v = valued([pos(ETF, "fund", weight="60.00", gain="-40.00"), pos(STOCK, weight="25.00"),
                    pos(BTC, "crypto", weight="5.00", gain="-31.00")])
        self.assertEqual(self.keys(v), [(f"loss:{BTC}:2026-12", "depot_risk"), (f"weight:{STOCK}:2026-12", "depot_risk")])

    def test_old_holdings_say_nothing(self):
        self.assertEqual(self.keys(valued([pos(STOCK, day="9.00")], age=80)), [])

    def test_limits_from_file(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "rules.json")
            self.assertEqual(rules.load(path), rules.DEFAULTS)
            with open(path, "w") as f:
                json.dump({"move_pct": 4, "day_pct": "x", "unknown": 1, "loss_pct": -5, "concentration_pct": True}, f)
            lim = rules.load(path)
            self.assertEqual(lim, {**rules.DEFAULTS, "move_pct": 4})
            self.assertEqual(self.keys(valued([pos(STOCK, day="4.50")]), limits=lim),
                             [(f"move:{STOCK}:2026-12-03", "depot_move")])
            with open(path, "w") as f:
                f.write("{broken")
            self.assertEqual(rules.load(path), rules.DEFAULTS)


class ServerTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.now = T0 + timedelta(minutes=5)
        self.src = FakeSources()
        self.hints = []
        self.timers = []
        server.state = server.State(self.tmp.name, get_json=self.src, clock=lambda: self.now, hints=FakeHints(self.hints),
                                    get_text=self.src)  # fails on any URL it does not know
        server.state.quotes.pause = 0
        server.mcp._session_manager = None  # the SDK runs a session manager once per instance
        from starlette.testclient import TestClient
        self.client = TestClient(server.build_app(), base_url="http://127.0.0.1:8130")  # as nginx sends it
        self.client.__enter__()

    def tearDown(self):
        for t in self.timers:  # a push still writing its files would race the cleanup
            t.join()
        self.client.__exit__(None, None, None)
        server.state.research.store.close()
        self.tmp.cleanup()

    def push(self, body, token="push-t"):
        return self.client.post("/portfolio/snapshot", json=body, headers={"Authorization": f"Bearer {token}"})

    def call(self, tool, args=None, token="read-t"):
        r = self.client.post("/portfolio/mcp", headers={
            "Authorization": f"Bearer {token}", "Accept": "application/json, text/event-stream",
            "Content-Type": "application/json"},
            json={"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": tool, "arguments": args or {}}})
        if r.status_code != 200:
            return r.status_code, None
        return 200, json.loads(r.json()["result"]["content"][0]["text"])

    def test_tokens(self):
        self.assertEqual(self.push({"tr_status": "ready"}, token="read-t").status_code, 401)
        self.assertEqual(self.push({"tr_status": "ready"}, token="").status_code, 401)
        self.assertEqual(self.call("portfolio_overview", token="push-t")[0], 401)
        self.assertEqual(self.client.get("/portfolio/other").status_code, 401)

    def test_push_and_read(self):
        self.assertEqual(self.call("portfolio_overview")[1], {"error": "no holdings received from the Pi yet"})
        r = self.push({"tr_status": "ready", "at": "x", "snapshot": snapshot.make(holdings())})
        self.assertEqual(r.json(), {"ok": True, "positions": 3})
        code, o = self.call("portfolio_overview")
        self.assertEqual(code, 200)
        self.assertEqual(o["positions"], 3)
        self.assertEqual(o["total"]["value"], "2153.34")  # 1305 + 2 * 202 + 0.01 * 44434
        self.assertEqual(o["cash_eur"], "1234.56")
        self.assertEqual(o["notes"], [])
        self.assertEqual(o["movers_today"][0]["isin"], BTC)
        _, p = self.call("portfolio_positions", {"query": "apple"})
        self.assertEqual([x["isin"] for x in p["positions"]], [STOCK])
        _, h = self.call("portfolio_history", {"days": 5})
        self.assertEqual(list(h), ["2026-12-03"])

    def test_bad_snapshot_and_status(self):
        self.assertEqual(self.push({"tr_status": "hacked"}).status_code, 422)
        self.assertEqual(self.push({"tr_status": "ready", "snapshot": {"version": 1}}).status_code, 422)
        r = self.client.post("/portfolio/snapshot", content=b"not json",
                             headers={"Authorization": "Bearer push-t"})
        self.assertEqual(r.status_code, 400)
        self.push({"tr_status": "ready", "snapshot": snapshot.make(holdings())})
        self.push({"tr_status": "needs_login"})
        _, o = self.call("portfolio_overview")
        self.assertTrue(o["notes"][0].startswith("Trade Republic: needs_login"))

    def text(self, tool, args=None):
        r = self.client.post("/portfolio/mcp", headers={
            "Authorization": "Bearer read-t", "Accept": "application/json, text/event-stream",
            "Content-Type": "application/json"},
            json={"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": tool, "arguments": args or {}}})
        return r.json()["result"]["content"][0]["text"]

    def poll(self, token="push-t"):
        return self.client.get("/portfolio/login", headers={"Authorization": f"Bearer {token}"})

    def pi_later(self, body, delay=0.3):
        """The Pi answering while a login tool waits."""
        t = threading.Timer(delay, lambda: asyncio.run(server.state.receive(body)))
        self.timers.append(t)
        t.start()
        return t

    def test_lost_session_hint(self):
        self.push({"tr_status": "ready", "snapshot": snapshot.make(holdings())})
        self.push({"tr_status": "needs_login"})
        self.push({"tr_status": "needs_login"})  # still lost: no second hint
        login = lambda: [h for h in self.hints if h[0] == "tr_login"]  # noqa: E731
        self.assertEqual(login(), [("tr_login", "login", True)])
        self.push({"tr_status": "ready"})
        self.push({"tr_status": "needs_login"})  # lost again after a login: reported again
        self.assertEqual(len(login()), 2)

    def test_rules_hint_once(self):
        self.src.ls_prices["44039"] = (136.0, 128.0)  # +6.25 % today, within 5 % of Trade Republic's 130
        self.push({"tr_status": "ready", "snapshot": snapshot.make(holdings())})
        etf = [h for h in self.hints if h[0].startswith(f"move:{ETF}:")]
        self.assertEqual([(k, urgent) for k, _, urgent in etf], [(etf[0][0], False)])
        self.assertIn(("depot_move", False), [(k, u) for key, k, u in self.hints if key.startswith(f"move:{BTC}:")])
        n = len(self.hints)
        run(server.state.tick())
        self.now += timedelta(hours=13)
        run(server.state.tick())
        self.assertEqual(len(self.hints), n)  # each matter once

    def test_login_through_the_assistant(self):
        old = server.WAIT_FOR_PI
        server.WAIT_FOR_PI = 2
        try:
            self.assertEqual(self.poll(token="read-t").status_code, 401)
            self.assertEqual(self.poll().json(), {"request": None})
            self.push({"tr_status": "ready"})
            self.assertIn("logged in already", self.text("portfolio_login_start"))
            self.push({"tr_status": "needs_login"})
            self.assertIn("did not answer", self.text("portfolio_login_start"))
            self.assertEqual(self.poll().json(), {"request": "start"})
            self.assertEqual(self.poll().json(), {"request": None})  # handed out once

            self.now += timedelta(seconds=10)
            self.assertIn("login_start first", self.text("portfolio_login_code", {"code": "1234"}))
            self.pi_later({"tr_status": "needs_code", "detail": "code sent to the app, valid 120 s"})
            self.assertIn("sent a code", self.text("portfolio_login_start"))
            self.assertIn("four digits", self.text("portfolio_login_code", {"code": "12a4"}))

            self.now += timedelta(seconds=10)
            t = self.pi_later({"tr_status": "needs_code", "detail": "Trade Republic did not accept the code"})
            self.assertIn("did not accept", self.text("portfolio_login_code", {"code": "1234"}))
            t.join()
            self.assertEqual(self.poll().json(), {"request": "code", "code": "1234"})

            self.now += timedelta(seconds=10)
            self.pi_later({"tr_status": "ready", "snapshot": snapshot.make(holdings())})
            self.assertIn("Logged in", self.text("portfolio_login_code", {"code": "5678"}))
            self.assertEqual(self.call("portfolio_overview")[1]["positions"], 3)

            self.now += timedelta(seconds=10)
            self.push({"tr_status": "needs_code"})
            self.assertIsNone(server.state.give_code("1111"))  # never picked up
            self.now += server.CODE_TTL + timedelta(seconds=1)
            self.assertEqual(self.poll().json(), {"request": None})
        finally:
            server.WAIT_FOR_PI = old

    def test_market_hours(self):
        berlin = server.BERLIN
        self.assertTrue(server.market_open(datetime(2026, 12, 3, 8, 0, tzinfo=berlin)))
        self.assertFalse(server.market_open(datetime(2026, 12, 3, 23, 30, tzinfo=berlin)))
        self.assertFalse(server.market_open(datetime(2026, 12, 5, 12, 0, tzinfo=berlin)))  # Saturday

    def test_tick_outside_hours_is_crypto_only(self):
        self.push({"tr_status": "ready", "snapshot": snapshot.make(holdings())})
        self.src.calls.clear()
        self.now = datetime(2026, 12, 5, 12, 0, tzinfo=timezone.utc)  # Saturday, last full refresh recent?
        server.state.last_full = self.now - timedelta(hours=1)
        run(server.state.tick())
        self.assertEqual([u for u, _ in self.src.calls], [quotes.CG_PRICE])
        server.state.last_full = self.now - timedelta(hours=4)
        self.src.calls.clear()
        run(server.state.tick())
        self.assertIn(quotes.LS_CHART, [u for u, _ in self.src.calls])


if __name__ == "__main__":
    unittest.main()
