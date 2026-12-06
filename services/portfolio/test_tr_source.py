"""Offline tests of tr_source (#53): the read-only guard, the login state machine and the holdings
fetch, against a fake HTTP transport and a fake websocket. No network, no account.
Run: python -m unittest -v test_tr_source
"""
import asyncio
import inspect
import json
import logging
import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import requests
from requests.cookies import create_cookie

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tr_source  # noqa: E402
from tr_source import ReadOnlyApi, trapi  # noqa: E402

PHONE, PIN, CODE = "+4915100000000", "8642", "1357"
PROCESS = "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0"
API = "https://api.traderepublic.com"

# pytr's api methods, each in one class. A method not listed here (new in a pytr update) fails
# test_every_pytr_method_is_classified: decide whether it may read, or add it to BLOCKED.
READ = {"compact_portfolio", "account_pairs", "cash", "available_cash_for_payout", "portfolio_status",
        "instrument_details", "ticker", "settings", "relationships"}
BLOCKED = {
    # change the account
    "limit_order", "market_order", "stop_market_order", "cancel_order", "create_savings_plan",
    "change_savings_plan", "cancel_savings_plan", "create_price_alarm", "cancel_price_alarm",
    "add_watchlist", "remove_watchlist", "subscribe_news", "unsubscribe_news", "payout", "confirm_payout",
    "switch_account",
    # reads the assistant does not need (yet): refused until a change adds them on purpose
    "portfolio", "watchlist", "portfolio_history", "instrument_suitability", "stock_details", "performance",
    "performance_history", "experience", "motd", "neon_cards", "timeline", "timeline_detail",
    "timeline_detail_order", "timeline_detail_savings_plan", "timeline_transactions", "timeline_activity_log",
    "timeline_detail_v2", "search_tags", "search_suggested_tags", "search", "search_derivative",
    "order_overview", "price_for_order", "cash_available_for_order", "size_available_for_order",
    "savings_plan_overview", "savings_plan_parameters", "price_alarm_overview", "news", "news_subscriptions",
    "order_cost", "savings_plan_cost",
}
# Plumbing: the login and the connection, covered by the state machine tests.
PLUMBING = {"initiate_weblogin", "resend_weblogin", "complete_weblogin", "weblogin_needs_authenticator",
            "save_websession", "resume_websession", "close", "subscribe", "unsubscribe", "recv", "run_blocking"}


def resp(status, body=None, headers=None):
    r = requests.Response()
    r.status_code = status
    r._content = json.dumps(body).encode() if body is not None else b""
    r.headers.update(headers or {})
    r.url = API
    r.encoding = "utf-8"
    return r


class FakeHttp:
    """Answers pytr's HTTP requests; records what reached it (i.e. passed the guard)."""

    def __init__(self, source=None):
        self.calls, self.source = [], source
        self.login_status = 200
        self.code_status = 200
        self.session_ok = True

    def __call__(self, method, url, *args, **kwargs):
        path = url.replace(API, "")
        self.calls.append((method, path))
        if path == "/api/v1/auth/web/login":
            if self.login_status != 200:
                return resp(self.login_status, {}, {"Retry-After": "1200"} if self.login_status == 429 else None)
            return resp(200, {"processId": PROCESS, "countdownInSeconds": 30})
        if path.startswith(f"/api/v1/auth/web/login/{PROCESS}/"):
            if self.code_status != 200:
                return resp(self.code_status, {"errors": [{"errorCode": "VALIDATION_CODE_INVALID"}]})
            jar = self.source.api._websession.cookies
            jar.set_cookie(create_cookie("tr_session", "s1", domain=".traderepublic.com"))
            jar.set_cookie(create_cookie("tr_refresh", "r1", domain=".traderepublic.com"))
            return resp(200, {})
        if path == "/api/v1/auth/web/session":
            return resp(200 if self.session_ok else 401, {})
        if path == "/api/v2/auth/account":
            return resp(200 if self.session_ok else 401, {"securitiesAccountNumber": "0000000001"})
        return resp(200, {})


class FakeSocket:
    """pytr's websocket: answers subscriptions from `answers` (topic -> payload or callable)."""

    def __init__(self, answers):
        self.answers, self.sent, self.close_code = answers, [], None
        self.queue = asyncio.Queue()

    async def send(self, message):
        self.sent.append(message)
        if message.startswith("connect "):
            await self.queue.put("connected")
        elif message.startswith("sub "):
            _, sid, payload = message.split(" ", 2)
            payload = json.loads(payload)
            answer = self.answers.get(payload["type"])
            if callable(answer):
                answer = answer(payload)
            if answer is None:
                return
            code = "E" if isinstance(answer, dict) and "errors" in answer else "A"
            await self.queue.put(f"{sid} {code} {json.dumps(answer)}")

    async def recv(self):
        return await self.queue.get()

    async def close(self):
        self.close_code = 1000

    def topics(self):
        return [json.loads(m.split(" ", 2)[2])["type"] for m in self.sent if m.startswith("sub ")]


def socket_patch(sock):
    async def connect(*_args, **_kwargs):
        return sock
    return mock.patch.object(trapi.websockets, "connect", connect)


class Temp(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)
        self.now = 1_800_000_000.0

    def tearDown(self):
        self.tmp.cleanup()

    def source(self, http=None):
        http = http or FakeHttp()
        src = tr_source.TRSource(self.dir, tr_source.Credentials(PHONE, PIN), waf="", transport=http,
                                 clock=lambda: self.now)
        http.source = src
        return src, http

    def api(self, http=None):
        a = ReadOnlyApi(phone_no=PHONE, pin=PIN, save_cookies=False, waf_token="")
        a._send_http = http or FakeHttp()
        return a


class GuardTest(Temp):
    def test_http_allowlist(self):
        for method, path in [("POST", "/api/v1/auth/web/login"), ("POST", f"/api/v1/auth/web/login/{PROCESS}/1357"),
                             ("POST", f"/api/v1/auth/web/login/{PROCESS}/resend"), ("GET", "/api/v1/auth/web/session"),
                             ("GET", "/api/v2/auth/account"), ("GET", f"/api/v2/auth/web/login/processes/{PROCESS}"),
                             ("GET", "/api/v1/customer/relationships/detailed")]:
            tr_source.check_http(method, API + path)
        for method, url in [("POST", API + "/api/v1/payout"), ("POST", API + f"/api/v1/payout/{PROCESS}/code"),
                            ("GET", API + "/api/v1/user/costtransparency"), ("POST", API + "/api/v2/auth/web/session"),
                            ("DELETE", API + "/api/v2/auth/account"), ("POST", API + "/api/v2/auth/account"),
                            ("GET", API + "/api/v2/auth/account?x=1"), ("GET", "http://api.traderepublic.com/api/v2/auth/account"),
                            ("GET", "https://evil.example/api/v2/auth/account"),
                            ("GET", "https://api.traderepublic.com.evil.example/api/v2/auth/account"),
                            ("POST", API + "/api/v1/auth/web/login/../../payout")]:
            with self.assertRaises(PermissionError, msg=f"{method} {url}"):
                tr_source.check_http(method, url)

    def test_refused_request_never_reaches_the_transport(self):
        http = FakeHttp()
        a = self.api(http)
        with self.assertRaises(PermissionError):
            a._websession.post(API + "/api/v1/payout", data={"amount": 1})
        with self.assertRaises(PermissionError):
            a._web_request("/api/v1/payout", method="POST")
        self.assertNotIn(("POST", "/api/v1/payout"), http.calls)

    def test_refused_message_never_reaches_the_socket(self):
        tr_source.check_ws('sub 3 {"type": "cash"}')
        tr_source.check_ws("unsub 3")
        tr_source.check_ws('connect 31 {"locale": "de"}')
        for message in ['sub 4 {"type": "simpleCreateOrder", "parameters": {}}', 'sub 4 {"type": "cancelOrder"}',
                        "sub 4 not-json", 'sub x {"type": "cash"}', "echo 1", b"binary", "unsub all"]:
            with self.assertRaises(PermissionError, msg=message):
                tr_source.check_ws(message)

        async def raw():
            sock = FakeSocket({})
            guarded = tr_source.GuardedSocket(sock)
            with self.assertRaises(PermissionError):
                await guarded.send('sub 1 {"type": "createSavingsPlan"}')
            self.assertEqual(sock.sent, [])
        asyncio.run(raw())

    def test_pytr_direct_requests_refused(self):
        for name in ("request", "get", "post"):
            with self.assertRaises(PermissionError):
                getattr(trapi.requests, name)("POST", API + "/api/v1/payout")

    def test_every_pytr_method_is_classified(self):
        public = {n for n, f in inspect.getmembers(trapi.TradeRepublicApi)
                  if not n.startswith("_") and (callable(f) or isinstance(f, property))}
        unknown = public - READ - BLOCKED - PLUMBING
        self.assertFalse(unknown, f"new pytr methods, classify them in test_tr_source.py: {sorted(unknown)}")
        self.assertFalse(READ & BLOCKED)

    def test_blocked_methods_are_refused(self):
        def dummy(param):
            return {"isin": "DE0000000001", "exchange": "LSX", "timeframe": "1y", "range": "1y"}.get(param.name, "1")

        async def run():
            http, sock = FakeHttp(), FakeSocket({})
            a = self.api(http)
            with socket_patch(sock):
                for name in sorted(BLOCKED):
                    fn = getattr(a, name)
                    args = [dummy(p) for p in inspect.signature(fn).parameters.values()
                            if p.default is inspect.Parameter.empty and p.kind == p.POSITIONAL_OR_KEYWORD]
                    with self.subTest(name), self.assertRaises(PermissionError):
                        out = fn(*args)
                        if inspect.isawaitable(out):
                            await out
            self.assertTrue(set(sock.topics()) <= tr_source.READ_TOPICS, sock.topics())
            for method, path in http.calls:
                tr_source.check_http(method, API + path)
        asyncio.run(run())

    def test_read_methods_send_their_topic(self):
        async def run():
            sock = FakeSocket({})
            a = self.api()
            with socket_patch(sock):
                await a.compact_portfolio()
                await a.cash()
                await a.account_pairs()
                await a.available_cash_for_payout()
                await a.portfolio_status()
                await a.instrument_details("DE0000000001")
                await a.ticker("DE0000000001", exchange="LSX")
            self.assertEqual(sock.topics(), ["compactPortfolioByType", "cash", "accountPairs",
                                             "availableCashForPayout", "portfolioStatus", "instrument", "ticker"])
        asyncio.run(run())


class LoginTest(Temp):
    def test_without_cookies_no_code_is_sent(self):
        src, http = self.source()
        self.assertEqual(src.connect(), tr_source.NEEDS_LOGIN)
        self.assertEqual(http.calls, [])

    def test_login_with_code(self):
        src, http = self.source()
        self.assertEqual(src.start_login(), tr_source.CODE_WINDOW)
        self.assertEqual(src.status(), tr_source.NEEDS_CODE)
        # a second start while the code is valid sends no second code
        self.now += 5
        self.assertEqual(src.start_login(), tr_source.CODE_WINDOW - 5)
        self.assertEqual(http.calls.count(("POST", "/api/v1/auth/web/login")), 1)
        self.assertEqual(src.submit_code(" 13 57 "), tr_source.READY)
        self.assertEqual(src.status(), tr_source.READY)
        self.assertTrue(src.cookies.exists())
        if os.name == "posix":
            self.assertEqual(src.cookies.stat().st_mode & 0o777, 0o600)
        self.assertNotIn(PIN, src.cookies.read_text())
        self.assertNotIn(PIN, src.state_file.read_text())

    def test_code_checks(self):
        src, http = self.source()
        with self.assertRaises(tr_source.LoginError):
            src.submit_code(CODE)  # no login running
        src.start_login()
        with self.assertRaises(tr_source.LoginError):
            src.submit_code("12a4")
        self.assertFalse(any(p.endswith("12a4") for _, p in http.calls))
        http.code_status = 400
        with self.assertRaises(tr_source.LoginError):
            src.submit_code("0000")
        self.assertEqual(src.status(), tr_source.NEEDS_CODE)  # may try again within the countdown
        self.now += 60
        self.assertEqual(src.status(), tr_source.NEEDS_CODE)  # longer than TR's SMS countdown
        self.now += tr_source.CODE_WINDOW
        self.assertEqual(src.status(), tr_source.NEEDS_LOGIN)  # the code expired

    def test_resume_after_restart(self):
        src, http = self.source()
        src.start_login()
        src.submit_code(CODE)
        again, http2 = self.source()
        self.assertEqual(again.status(), tr_source.NEEDS_LOGIN)  # no api in a new process
        self.assertEqual(again.connect(), tr_source.READY)
        self.assertIn(("GET", "/api/v2/auth/account"), http2.calls)
        self.assertFalse(any("login" in p for _, p in http2.calls))

    def test_expired_session_needs_login(self):
        src, _ = self.source()
        src.start_login()
        src.submit_code(CODE)
        again, http2 = self.source()
        http2.session_ok = False
        self.assertEqual(again.connect(), tr_source.NEEDS_LOGIN)
        self.assertFalse(again.cookies.exists())

    def test_fresh_session_is_not_checked_again(self):
        src, http = self.source()
        src.start_login()
        src.submit_code(CODE)
        n = len(http.calls)
        self.now += 60
        self.assertEqual(src.connect(), tr_source.READY)
        self.assertEqual(len(http.calls), n)
        self.now += tr_source.FRESH_SECONDS
        self.assertEqual(src.connect(), tr_source.READY)
        self.assertGreater(len(http.calls), n)

    def test_429_backs_off_across_restarts(self):
        src, http = self.source()
        http.login_status = 429
        with self.assertRaises(tr_source.BackoffError):
            src.start_login()
        self.assertEqual(src.status(), tr_source.BACKOFF)
        n = len(http.calls)
        again, http2 = self.source()
        with self.assertRaises(tr_source.BackoffError):
            again.start_login()
        self.assertEqual(http2.calls, [])
        self.assertEqual(len(http.calls), n)
        self.now += 1200
        http2.login_status = 200
        self.assertEqual(again.start_login(), tr_source.CODE_WINDOW)

    def test_secrets_never_logged(self):
        records = []

        class Keep(logging.Handler):
            def emit(self, record):
                records.append(self.format(record))

        handler = Keep(level=logging.DEBUG)
        loggers = [logging.getLogger(), logging.getLogger("api"), logging.getLogger("portfolio.tr")]
        for lg in loggers:
            lg.addHandler(handler)
        old = logging.getLogger().level
        logging.getLogger().setLevel(logging.DEBUG)
        try:
            src, http = self.source()
            src.start_login()
            http.code_status = 401
            with self.assertRaises(tr_source.LoginError) as bad:
                src.submit_code("2468")
            http.code_status = 200
            src.submit_code(CODE)
            self.assertNotIn("2468", str(bad.exception))
            self.assertNotIn(PIN, repr(src.creds))
        finally:
            for lg in loggers:
                lg.removeHandler(handler)
            logging.getLogger().setLevel(old)
        text = "\n".join(records)
        self.assertTrue(records)
        for secret in (PIN, CODE, "2468", PHONE):
            self.assertNotIn(secret, text)

    def test_credentials_file(self):
        f = self.dir / "tr.json"
        f.write_text(json.dumps({"phone": f" {PHONE} ", "pin": PIN}))
        c = tr_source.load_credentials(f)
        self.assertEqual((c.phone, c.pin), (PHONE, PIN))
        self.assertNotIn(PIN, repr(c))


class FetchTest(Temp):
    ANSWERS = {
        "compactPortfolioByType": {"categories": [
            {"categoryType": "stocksAndETFs", "positions": [
                {"isin": "IE00B4L5Y983", "netSize": "12.5", "averageBuyIn": "80.10"},
                {"isin": "US0000000002", "netSize": "3", "averageBuyIn": "150"}]},
            {"categoryType": "crypto", "positions": [{"isin": "XF000BTC0017", "netSize": "0.01", "averageBuyIn": "40000"}]},
        ]},
        "cash": [{"accountNumber": "x", "currencyId": "EUR", "amount": 1234.56}],
        "instrument": lambda p: {
            "IE00B4L5Y983": {"shortName": "World ETF", "typeId": "fund", "exchangeIds": ["LSX", "XETRA"]},
            "US0000000002": {"shortName": "Some Corp", "typeId": "stock", "exchangeIds": ["LSX"]},
            "XF000BTC0017": {"shortName": "Bitcoin", "typeId": "crypto", "exchangeIds": ["BHS"]},
        }[p["id"]],
        "ticker": lambda p: {
            "IE00B4L5Y983.LSX": {"last": {"price": "95.20", "time": 1800000000000}},
            "US0000000002.LSX": {"errors": [{"errorCode": "NO_PRICE"}]},
            "XF000BTC0017.BHS": {"last": {"price": "60000", "time": 1800000000000}},
        }[p["id"]],
    }

    def logged_in(self):
        src, http = self.source()
        src.start_login()
        src.submit_code(CODE)
        return src, http

    def test_holdings(self):
        src, _ = self.logged_in()
        sock = FakeSocket(self.ANSWERS)
        with socket_patch(sock):
            h = asyncio.run(src.fetch_holdings(timeout=2))
        self.assertEqual(h["cash"], [{"amount": "1234.56", "currency": "EUR"}])
        by = {p["isin"]: p for p in h["positions"]}
        self.assertEqual(by["IE00B4L5Y983"], {"isin": "IE00B4L5Y983", "quantity": "12.5", "average_buy_in": "80.10",
                                              "name": "World ETF", "type": "fund", "exchanges": ["LSX", "XETRA"],
                                              "price": "95.20", "price_time": 1800000000000})
        self.assertIsNone(by["US0000000002"]["price"])  # one missing price does not lose the rest
        self.assertEqual(by["XF000BTC0017"]["price"], "60000")
        self.assertEqual(h["fetched_at"], self.now)
        self.assertTrue(set(sock.topics()) <= tr_source.READ_TOPICS)
        self.assertEqual(sock.close_code, 1000)

    def test_missing_answer_times_out(self):
        src, _ = self.logged_in()
        answers = dict(self.ANSWERS, cash=None)
        with socket_patch(FakeSocket(answers)), self.assertRaises(TimeoutError):
            asyncio.run(src.fetch_holdings(timeout=0.2))

    def test_websocket_error_drops_the_session(self):
        src, _ = self.logged_in()
        answers = dict(self.ANSWERS, cash={"errors": [{"errorCode": "AUTHENTICATION_ERROR"}]})
        with socket_patch(FakeSocket(answers)), self.assertRaises(tr_source.LoginError) as e:
            asyncio.run(src.fetch_holdings(timeout=2))
        self.assertIn("AUTHENTICATION_ERROR", str(e.exception))
        self.assertIsNone(src.api)

    def test_no_session_no_fetch(self):
        src, http = self.source()
        with self.assertRaises(tr_source.LoginError):
            asyncio.run(src.fetch_holdings())
        self.assertEqual(http.calls, [])


if __name__ == "__main__":
    unittest.main()
