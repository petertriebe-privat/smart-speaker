"""Google's hosted Workspace MCP servers as an upstream of google_server.py (issue #44).

From 2027-02-01 Google wants AI agents to reach Workspace data through its MCP servers, not its
REST APIs. The server agent cannot be pointed at them itself: their access token expires after an
hour, and google_server.py's policy (one Drive folder, no trash, read-only calendars and contacts)
would be lost. So google_server.py keeps its tools and calls these servers behind them, with the
token of an agentic OAuth client (tools/google_auth.py --mcp, "Use this client for an AI-powered
agent") that is refreshed here. As core/internal/google/workspace.go:

- https://<product>mcp.googleapis.com/mcp/v1self for calendar, gmail, drive, tasks, sheets (the
  endpoint for hosts without form elicitation); people has https://people.googleapis.com/mcp/v1.
- One session per product, made at the first call; a 401 fetches a new token once.
- A tool Google refuses with -32021 (it wants the user's approval by form elicitation) raises
  NeedsApproval: the caller uses REST while that is allowed (until REST_UNTIL), see #51.
"""

import datetime as dt
import json
import os
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

CREDENTIALS = os.environ.get("GOOGLE_AGENT_CREDENTIALS", "/run/secrets/google_agent.json")
# REST for agents is allowed until this day (Google's rule; as core's GOOGLE_REST_UNTIL).
REST_UNTIL = dt.date.fromisoformat(os.environ.get("GOOGLE_REST_UNTIL", "2027-02-01"))
PROTOCOL = "2025-06-18"
TIMEOUT = 60
MAX_REPLY = 512 << 10


class NeedsApproval(Exception):
    """Google wants the user's approval for this tool (form elicitation, -32021)."""


class UpstreamError(Exception):
    pass


def endpoint(product: str) -> str:
    if product == "people":
        return "https://people.googleapis.com/mcp/v1"
    return f"https://{product}mcp.googleapis.com/mcp/v1self"


def configured() -> bool:
    """Whether the agentic login exists."""
    return os.path.exists(CREDENTIALS)


def rest_allowed(today: dt.date | None = None) -> bool:
    return (today or dt.date.today()) < REST_UNTIL


class Token:
    """The agentic client's access token, refreshed 5 minutes before it expires."""

    def __init__(self, path=CREDENTIALS, url="https://oauth2.googleapis.com/token"):
        self.path, self.url = path, url
        self.value, self.until = "", 0.0
        self.lock = threading.Lock()

    def get(self, fresh=False) -> str:
        with self.lock:
            if fresh or time.time() >= self.until:
                with open(self.path, encoding="utf-8") as f:
                    c = json.load(f)
                body = urllib.parse.urlencode({"client_id": c["client_id"], "client_secret": c["client_secret"],
                                               "refresh_token": c["refresh_token"],
                                               "grant_type": "refresh_token"}).encode()
                try:
                    with urllib.request.urlopen(self.url, body, timeout=30) as r:
                        answer = json.load(r)
                except urllib.error.HTTPError as e:
                    raise UpstreamError(f"Google's agent login was refused (HTTP {e.code}): log in again with "
                                        "tools/google_auth.py --mcp") from None
                self.value = answer["access_token"]
                self.until = time.time() + answer.get("expires_in", 3600) - 300
            return self.value


class Product:
    """One hosted MCP server, one request at a time."""

    def __init__(self, product: str, token: Token, url: str | None = None):
        self.product, self.token, self.url = product, token, url or endpoint(product)
        self.session = ""
        self.ready = False
        self.next_id = 0
        self.lock = threading.Lock()

    def _post(self, message: dict, retry=True) -> dict | None:
        headers = {"Authorization": "Bearer " + self.token.get(), "Content-Type": "application/json",
                   "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": PROTOCOL}
        if self.session:
            headers["Mcp-Session-Id"] = self.session
        req = urllib.request.Request(self.url, data=json.dumps(message).encode(), headers=headers, method="POST")
        try:
            with urllib.request.urlopen(req, timeout=TIMEOUT) as r:
                self.session = r.headers.get("Mcp-Session-Id") or self.session
                data = r.read(MAX_REPLY + 1)
                kind = r.headers.get("Content-Type", "")
        except urllib.error.HTTPError as e:
            if e.code == 401 and retry:
                self.token.get(fresh=True)
                return self._post(message, retry=False)
            raise UpstreamError(f"Google {self.product} MCP: HTTP {e.code} {e.read(400).decode(errors='replace')}") from None
        except OSError as e:
            raise UpstreamError(f"Google {self.product} MCP not reachable ({e})") from None
        if len(data) > MAX_REPLY:
            raise UpstreamError(f"Google {self.product} MCP: answer larger than {MAX_REPLY} bytes")
        if "id" not in message or not data.strip():
            return None
        if "text/event-stream" in kind:  # the last data line that is the answer
            for line in reversed(data.decode().splitlines()):
                if line.startswith("data:"):
                    data = line[5:].encode()
                    break
        return json.loads(data)

    def _request(self, method: str, params: dict) -> dict:
        self.next_id += 1
        answer = self._post({"jsonrpc": "2.0", "id": self.next_id, "method": method, "params": params}) or {}
        if "error" in answer:
            error = answer["error"]
            if error.get("code") == -32021:
                raise NeedsApproval(f"{self.product}: {error.get('message', '')}")
            raise UpstreamError(f"Google {self.product} MCP: {error.get('message', error)}")
        return answer.get("result", {})

    def call(self, tool: str, arguments: dict) -> dict:
        """The tool's result as a dict (structuredContent, else its text as JSON)."""
        with self.lock:
            if not self.ready:
                self._request("initialize", {"protocolVersion": PROTOCOL, "capabilities": {},
                                             "clientInfo": {"name": "mcp-servers", "version": "1"}})
                self._post({"jsonrpc": "2.0", "method": "notifications/initialized"})
                self.ready = True
            result = self._request("tools/call", {"name": tool, "arguments": arguments})
        text = "".join(c.get("text", "") for c in result.get("content", []) if c.get("type") == "text").strip()
        if result.get("isError"):
            raise UpstreamError(f"Google {self.product} {tool}: {text}")
        if isinstance(result.get("structuredContent"), dict):
            return result["structuredContent"]
        try:
            value = json.loads(text or "{}")
        except ValueError:
            return {"text": text}
        return value if isinstance(value, dict) else {"items": value}


_token = Token()
_products: dict[str, Product] = {}


def product(name: str) -> Product:
    if name not in _products:
        _products[name] = Product(name, _token)
    return _products[name]
