"""Offline tests of the Pi's watch (cli.Watch, #53): logins requested through the assistant, the
code, the keep-alive and the session log. A fake Trade Republic source, no network.
Run: python -m unittest -v test_cli
"""
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import cli  # noqa: E402
import tr_source  # noqa: E402

HOLDINGS = {"fetched_at": 1796392800.0, "cash": [{"amount": "10", "currency": "EUR"}], "positions": [
    {"isin": "IE00B4L5Y983", "quantity": "1", "average_buy_in": "100", "name": "World ETF", "type": "fund",
     "exchanges": ["LSX"], "price": "110", "price_time": None}]}


class FakeSource:
    """What Watch needs of TRSource. shared: the 'Trade Republic side' kept across instances."""

    def __init__(self, shared, clock):
        self.shared, self.clock = shared, clock
        self.state = {"status": shared["status"]}
        self.until = 0

    def status(self):
        if self.state["status"] == tr_source.NEEDS_CODE and self.clock() >= self.until:
            return tr_source.NEEDS_LOGIN
        return self.state["status"]

    def connect(self):
        if self.shared.get("backoff"):
            raise tr_source.BackoffError("wait")
        self.shared["connects"] += 1
        self.state["status"] = tr_source.READY if self.shared["session"] else tr_source.NEEDS_LOGIN
        self.shared["status"] = self.state["status"]
        return self.state["status"]

    def start_login(self):
        if self.shared.get("login_error"):
            raise tr_source.LoginError("WAF block")
        if self.connect() == tr_source.READY:
            return 0
        self.shared["codes_sent"] += 1
        self.state["status"] = tr_source.NEEDS_CODE
        self.until = self.clock() + 300
        return 300

    def submit_code(self, code):
        if code != "1357":
            raise tr_source.LoginError("Trade Republic did not accept the code")
        self.shared["session"] = True
        self.state["status"] = self.shared["status"] = tr_source.READY
        return tr_source.READY

    async def fetch_holdings(self):
        return HOLDINGS


class WatchTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.old = cli.STATE_DIR, cli.send
        cli.STATE_DIR = Path(self.tmp.name)
        self.now = 1000.0
        self.shared = {"status": tr_source.NEEDS_LOGIN, "session": False, "connects": 0, "codes_sent": 0}
        self.sent, self.requests = [], []
        cli.send = self.sent.append
        self.watch = cli.Watch(make_source=lambda: FakeSource(self.shared, lambda: self.now),
                               ask=lambda: self.requests.pop(0) if self.requests else {"request": None},
                               report=self.sent.append, clock=lambda: self.now)

    def tearDown(self):
        cli.STATE_DIR, cli.send = self.old
        self.tmp.cleanup()

    def statuses(self):
        return [(b["tr_status"], b.get("detail")) for b in self.sent]

    def log(self):
        path = cli.STATE_DIR / "session.log"
        return [json.loads(x)["event"] for x in path.read_text().splitlines()] if path.exists() else []

    def test_idle(self):
        self.assertEqual(self.watch.step(), cli.POLL_IDLE)
        self.assertEqual(self.sent, [])
        self.assertEqual(self.shared["connects"], 0)

    def test_login_with_a_wrong_then_the_right_code(self):
        self.requests = [{"request": "start"}]
        self.assertEqual(self.watch.step(), cli.POLL_CODE)
        self.assertEqual(self.statuses(), [("needs_code", "code sent to the app, valid 300 s")])
        self.requests = [{"request": "start"}]  # asked twice: no second code
        self.watch.step()
        self.assertEqual(self.shared["codes_sent"], 1)
        self.requests = [{"request": "code", "code": "0000"}]
        self.assertEqual(self.watch.step(), cli.POLL_CODE)
        self.assertEqual(self.statuses()[-1], ("needs_code", "Trade Republic did not accept the code"))
        self.requests = [{"request": "code", "code": "1357"}]
        self.assertEqual(self.watch.step(), cli.POLL_IDLE)
        last = self.sent[-1]
        self.assertEqual(last["tr_status"], "ready")
        self.assertEqual(last["snapshot"]["positions"][0]["isin"], "IE00B4L5Y983")
        self.assertEqual(self.log(), ["code_sent", "logged_in", "resumed"])
        self.assertIsNone(self.watch.lock)  # the timer's push may run again

    def test_code_expires(self):
        self.requests = [{"request": "start"}]
        self.watch.step()
        self.now += 301
        self.assertEqual(self.watch.step(), cli.POLL_IDLE)
        self.assertEqual(self.statuses()[-1], ("needs_login", "the code expired"))
        self.requests = [{"request": "code", "code": "1357"}]
        self.watch.step()
        self.assertEqual(self.statuses()[-1], ("needs_login", "no login was waiting for the code"))

    def test_start_with_a_good_session_needs_no_code(self):
        self.shared["session"] = True
        self.requests = [{"request": "start"}]
        self.watch.step()
        self.assertEqual(self.shared["codes_sent"], 0)
        self.assertEqual(self.sent[-1]["tr_status"], "ready")

    def test_start_fails(self):
        self.shared["login_error"] = True
        self.requests = [{"request": "start"}]
        self.watch.step()
        self.assertEqual(self.statuses(), [("error", "WAF block")])
        self.assertIsNone(self.watch.lock)
        self.shared["login_error"] = False
        self.shared["backoff"] = True
        self.requests = [{"request": "start"}]
        self.watch.step()
        self.assertEqual(self.statuses()[-1], ("backoff", "wait"))

    def test_keepalive_reports_a_lost_session_once(self):
        self.shared.update(session=True, status=tr_source.READY)
        self.now += cli.KEEPALIVE
        self.watch.step()
        self.assertEqual((self.shared["connects"], self.sent), (1, []))
        self.assertEqual(self.log(), ["resumed"])
        self.shared["session"] = False
        self.now += cli.KEEPALIVE
        self.watch.step()
        self.assertEqual(self.statuses(), [("needs_login", "the session expired")])
        self.now += cli.KEEPALIVE
        self.watch.step()
        self.assertEqual(len(self.sent), 1)
        self.assertEqual(self.log(), ["resumed", "lost"])

    def test_push_sends_the_status_without_a_session(self):
        cli.push_with(FakeSource(self.shared, lambda: self.now))
        self.assertEqual(self.statuses(), [("needs_login", None)])


if __name__ == "__main__":
    unittest.main()
