"""google_mcp and google_server's calendar over a fake Google: token endpoint and Calendar MCP server."""
import datetime as dt
import json
import os
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import google_mcp
import google_server


class Fake(BaseHTTPRequestHandler):
    calls: list = []
    tokens = 0
    refuse_list = False
    expire_once = False

    def log_message(self, *args):
        pass

    def answer(self, status, body, headers=None):
        data = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        for k, v in (headers or {}).items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if self.path == "/token":
            Fake.tokens += 1
            return self.answer(200, {"access_token": f"t{Fake.tokens}", "expires_in": 3600})
        if Fake.expire_once:
            Fake.expire_once = False
            return self.answer(401, {"error": "expired"})
        message = json.loads(body)
        Fake.calls.append((self.headers.get("Authorization"), message.get("method"), message.get("params", {})))
        if "id" not in message:
            self.send_response(202)
            self.end_headers()
            return
        reply = {"jsonrpc": "2.0", "id": message["id"]}
        params = message.get("params", {})
        if message["method"] == "initialize":
            reply["result"] = {"protocolVersion": google_mcp.PROTOCOL, "capabilities": {}}
        elif params.get("name") == "list_calendars":
            reply["result"] = {"isError": Fake.refuse_list, "content": [{"type": "text", "text": "restricted by DLP"}]} \
                if Fake.refuse_list else {"structuredContent": {"calendars": [
                    {"id": "main@example.org", "summary": "Main"}, {"id": "broken", "summary": "Broken"}]}}
        elif params.get("name") == "list_events":
            if params["arguments"].get("calendarId") == "broken":
                reply["result"] = {"isError": True, "content": [{"type": "text", "text": "not found"}]}
            else:
                events = [{"id": "1", "summary": "Zahnarzt", "start": {"dateTime": "2030-01-02T09:00:00+01:00"}},
                          {"id": "2", "summary": "abgesagt", "status": "cancelled", "start": {"date": "2030-01-03"}}]
                reply["result"] = {"content": [{"type": "text", "text": json.dumps({"events": events})}]}
        elif params.get("name") == "get_message":
            reply["error"] = {"code": -32021, "message": "This action requires user confirmation"}
        self.answer(200, reply, {"Mcp-Session-Id": "s1"})


class GoogleMCPTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), Fake)
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()
        cls.base = f"http://127.0.0.1:{cls.server.server_port}"
        cls.dir = tempfile.TemporaryDirectory()
        cls.creds = os.path.join(cls.dir.name, "agent.json")
        with open(cls.creds, "w", encoding="utf-8") as f:
            json.dump({"client_id": "c", "client_secret": "s", "refresh_token": "r"}, f)

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.dir.cleanup()

    def setUp(self):
        Fake.calls, Fake.tokens, Fake.refuse_list, Fake.expire_once = [], 0, False, False
        token = google_mcp.Token(self.creds, self.base + "/token")
        google_mcp._products.clear()
        google_mcp._products["calendar"] = google_mcp.Product("calendar", token, self.base + "/calendar")
        google_mcp._products["gmail"] = google_mcp.Product("gmail", token, self.base + "/gmail")
        google_mcp.CREDENTIALS = self.creds

    def test_session_and_structured_result(self):
        result = google_mcp.product("calendar").call("list_calendars", {})
        self.assertEqual(result["calendars"][0]["id"], "main@example.org")
        self.assertEqual([c[1] for c in Fake.calls], ["initialize", "notifications/initialized", "tools/call"])
        google_mcp.product("calendar").call("list_calendars", {})
        self.assertEqual(Fake.calls[-1][1], "tools/call", "initialize once per product")
        self.assertEqual(Fake.tokens, 1, "the token is kept")

    def test_expired_token_is_fetched_again_once(self):
        google_mcp.product("calendar").call("list_calendars", {})
        Fake.expire_once = True
        google_mcp.product("calendar").call("list_calendars", {})
        self.assertEqual(Fake.tokens, 2)
        self.assertEqual(Fake.calls[-1][0], "Bearer t2")

    def test_approval_wanted(self):
        with self.assertRaises(google_mcp.NeedsApproval):
            google_mcp.product("gmail").call("get_message", {"messageId": "x"})

    def test_calendar_events_over_mcp(self):
        text = google_server.calendar_sync(7, 0, "Zahn")
        self.assertIn("2030-01-02T09:00 | Main | Zahnarzt", text)
        self.assertNotIn("abgesagt", text)
        self.assertIn("not readable: Broken", text)
        args = [p["arguments"] for _, m, p in Fake.calls if m == "tools/call" and p["name"] == "list_events"]
        self.assertEqual(args[0]["fullText"], "Zahn")
        self.assertEqual(args[0]["timeZone"], google_server.TIMEZONE)
        self.assertNotIn("Z", args[0]["startTime"], "local times, as core sends them")

    def test_refused_calendar_list_after_the_cutoff_reads_the_main_calendar(self):
        Fake.refuse_list = True
        until = google_mcp.REST_UNTIL
        google_mcp.REST_UNTIL = dt.date(2000, 1, 1)
        try:
            text = google_server.calendar_sync(7, 0, "")
        finally:
            google_mcp.REST_UNTIL = until
        self.assertIn("Zahnarzt", text)
        args = [p["arguments"] for _, m, p in Fake.calls if m == "tools/call" and p["name"] == "list_events"]
        self.assertEqual(len(args), 1)
        self.assertNotIn("calendarId", args[0])

    def test_rest_refused_after_the_cutoff(self):
        until = google_mcp.REST_UNTIL
        google_mcp.REST_UNTIL = dt.date(2000, 1, 1)
        try:
            with self.assertRaisesRegex(RuntimeError, "#51"):
                google_server.call("GET", "https://gmail.googleapis.com/gmail/v1/users/me/labels")
        finally:
            google_mcp.REST_UNTIL = until
        self.assertTrue(google_mcp.rest_allowed(dt.date(2027, 1, 31)))
        self.assertFalse(google_mcp.rest_allowed(dt.date(2027, 2, 1)))


if __name__ == "__main__":
    unittest.main()
