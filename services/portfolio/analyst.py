"""The depot's analyst: an OpenHands agent on the same server that reads the figures (research.py)
and the web and answers with a judgement in a fixed form (analyst.md).

It runs with a profile of its own that may only search and read the web (services/openhands/finance):
the news it reads are written by strangers, and the OpenHands container holds keys. It gets the depot
in percent, no amounts, and no token of this service: the brief goes into the conversation, the answer
is fetched from it. The answer is checked here (validate) and never trusted further than text.

Limits (analyst.json in the state dir overrides LIMITS): runs per day and month, and OpenHands' own
cost figure per 30 days. With a subscription that figure is not billed, but it shows the use. No
run starts while the server is short of memory: an agent takes several hundred MB.

Environment: OPENHANDS_URL (http://127.0.0.1:8100), OPENHANDS_KEY (its session key; without it there is
no analyst), ANALYST_PROFILE (Finance), ANALYST_DIR (/projects/finance).
"""

import json
import logging
import os
from datetime import datetime, time, timedelta
from pathlib import Path
from zoneinfo import ZoneInfo

log = logging.getLogger("portfolio.analyst")

BERLIN = ZoneInfo("Europe/Berlin")
LIMITS = {"enabled": True, "runs_per_day": 2, "runs_per_month": 35, "cost_per_month": 15.0, "free_memory_mb": 900}
TIMEOUT = timedelta(minutes=30)
DONE = {"finished", "error", "stuck", "paused"}
VIEWS, EFFECTS, ATTENTION = {"positive", "neutral", "negative"}, {"positive", "negative", "mixed"}, {"none", "normal", "high"}
PROMPT = Path(__file__).with_name("analyst.md")


class ReportError(ValueError):
    pass


def free_memory_mb(path="/proc/meminfo"):
    """What the server can still give to programs, or None where that is not known. In a container
    this is the host's figure."""
    try:
        for line in Path(path).read_text(encoding="ascii").splitlines():
            if line.startswith("MemAvailable:"):
                return int(line.split()[1]) // 1024
    except (OSError, ValueError, IndexError):
        pass
    return None


class OpenHands:
    """The few requests to OpenHands' API."""

    def __init__(self, url, key, profile="Finance", directory="/projects/finance"):
        self.url, self.key, self.profile, self.directory = url.rstrip("/"), key, profile, directory

    async def _request(self, method, path, **kwargs):
        import httpx
        async with httpx.AsyncClient(timeout=60, headers={"X-Session-API-Key": self.key}) as client:
            r = await client.request(method, self.url + path, **kwargs)
            r.raise_for_status()
            return r.json()

    async def start(self, text):
        profiles = (await self._request("GET", "/api/agent-profiles"))["profiles"]
        ident = next((p["id"] for p in profiles if p["name"] == self.profile), None)
        if ident is None:  # never with another profile: those have a shell
            raise RuntimeError(f"no OpenHands profile {self.profile}")
        answer = await self._request("POST", "/api/conversations", json={
            "agent_profile_id": ident, "workspace": {"kind": "LocalWorkspace", "working_dir": self.directory},
            "initial_message": {"role": "user", "content": [{"type": "text", "text": text}], "run": True},
            "tags": {"source": "portfolio"}, "max_iterations": 40})
        return answer["id"]

    async def status(self, conversation):
        """(status, cost)."""
        c = await self._request("GET", f"/api/conversations/{conversation}")
        usage = ((c.get("stats") or {}).get("usage_to_metrics") or {}).values()
        return c.get("execution_status"), sum(float(m.get("accumulated_cost") or 0) for m in usage)

    async def answer(self, conversation):
        return (await self._request("GET", f"/api/conversations/{conversation}/agent_final_response")).get("response") or ""

    async def stop(self, conversation):
        await self._request("POST", f"/api/conversations/{conversation}/interrupt")

    @classmethod
    def from_env(cls):
        key = os.environ.get("OPENHANDS_KEY", "")
        return cls(os.environ.get("OPENHANDS_URL", "http://127.0.0.1:8100"), key,
                   os.environ.get("ANALYST_PROFILE", "Finance"),
                   os.environ.get("ANALYST_DIR", "/projects/finance")) if key else None


def _text(value, limit):
    if not isinstance(value, str):
        raise ReportError("text expected")
    return " ".join("".join(c if c.isprintable() else " " for c in value).split())[:limit]


def _list(value, limit):
    if not isinstance(value, list):
        raise ReportError("list expected")
    return value[:limit]


def _one_of(value, allowed):
    if value not in allowed:
        raise ReportError(f"one of {sorted(allowed)} expected")
    return value


def _share(value):
    if isinstance(value, bool) or not isinstance(value, (int, float)) or not 0 <= value <= 1:
        raise ReportError("number from 0 to 1 expected")
    return round(float(value), 2)


def validate(answer, isins):
    """The analyst's answer as a checked report. The last JSON object with a summary counts (a model
    may write a sentence before it); isins: the holdings, other positions are dropped."""
    decoder, found = json.JSONDecoder(), None
    at = answer.find("{")
    while at >= 0:
        try:
            value, end = decoder.raw_decode(answer, at)
        except ValueError:
            at = answer.find("{", at + 1)
            continue
        if isinstance(value, dict) and "summary" in value:
            found = value
        at = answer.find("{", end)
    if found is None:
        raise ReportError("no report in the answer")
    try:
        return {
            "summary": _text(found["summary"], 1200),
            "drivers": [{"what": _text(d["what"], 200), "effect": _one_of(d["effect"], EFFECTS), "why": _text(d["why"], 400),
                         "sources": [s[:400] for s in _list(d.get("sources", []), 4)
                                     if isinstance(s, str) and s.startswith("https://")]}
                        for d in _list(found.get("drivers", []), 5)],
            "positions": [{"isin": p["isin"], "view": _one_of(p["view"], VIEWS), "confidence": _share(p["confidence"]),
                           "why": _text(p["why"], 300)}
                          for p in _list(found.get("positions", []), 50) if p["isin"] in isins],
            "risks": [_text(r, 300) for r in _list(found.get("risks", []), 5)],
            "watch": [_text(w, 300) for w in _list(found.get("watch", []), 5)],
            "chance_up_21_days": _share(found["chance_up_21_days"]),
            "attention": _one_of(found.get("attention", "none"), ATTENTION),
            "attention_reason": _text(found.get("attention_reason") or "", 300),
        }
    except (KeyError, TypeError, AttributeError) as e:
        raise ReportError(f"malformed report: {type(e).__name__} {e}") from e


class Analyst:
    """Starts runs within the limits and collects their reports."""

    def __init__(self, store, api, clock, limits_file, memory=free_memory_mb):
        self.store, self.api, self.clock, self.limits_file = store, api, clock, Path(limits_file)
        self.memory = memory

    def limits(self):
        limits = dict(LIMITS)
        try:
            given = json.loads(self.limits_file.read_text(encoding="utf-8"))
            limits.update({k: v for k, v in given.items() if k in LIMITS and isinstance(v, (bool, int, float))})
        except OSError:
            pass
        except (ValueError, AttributeError):
            log.warning("%s is not valid: the defaults apply", self.limits_file.name)
        return limits

    def running(self):
        return next(iter(self.store.reports(status="running")), None)

    def blocked(self):
        """Why no run may start now, or None."""
        limits, now = self.limits(), self.clock()
        if self.api is None or not limits["enabled"]:
            return "the analyst is switched off"
        if self.running():
            return "an analysis is running already"
        midnight = now.astimezone(BERLIN).replace(hour=0, minute=0, second=0, microsecond=0)
        month = self.store.reports((now - timedelta(days=30)).isoformat(timespec="seconds"))
        today = [r for r in month if datetime.fromisoformat(r["started_at"]) >= midnight]
        if len(today) >= limits["runs_per_day"]:
            return f"today's {limits['runs_per_day']} analyses are used up"
        if len(month) >= limits["runs_per_month"]:
            return f"the {limits['runs_per_month']} analyses of 30 days are used up"
        if sum(r["cost"] or 0 for r in month) >= limits["cost_per_month"]:
            return "the cost limit of 30 days is reached"
        free = self.memory()
        if free is not None and free < limits["free_memory_mb"]:
            return f"the server is short of memory ({free} MB free)"
        return None

    def scheduled(self):
        """The name of the run that is due: weekdays before the market opens, Sunday evening for the
        week. Each once; a late start of the service catches up within three hours."""
        local = self.clock().astimezone(BERLIN)
        name, at = ("week", time(18, 0)) if local.weekday() == 6 else ("morning", time(6, 30))
        begin = datetime.combine(local.date(), at, BERLIN)
        if local.weekday() == 5 or not begin <= local < begin + timedelta(hours=3):
            return None
        key = f"{name} {local.date().isoformat()}"
        return None if self.store.get("scheduled") == key else key

    async def start(self, trigger, brief):
        """Returns None, or why it did not start."""
        why = self.blocked()
        if why:
            return why
        text = (f"{PROMPT.read_text(encoding='utf-8')}\nReason for this run: {trigger}\n\n"
                f"<data>\n{json.dumps(brief, ensure_ascii=False)}\n</data>\n")
        try:
            conversation = await self.api.start(text)
        except Exception as e:  # noqa: BLE001 - OpenHands down must not stop the watch
            log.warning("analysis not started: %s %s", type(e).__name__, e)
            return "OpenHands did not start the analysis"
        self.store.start_report(conversation, trigger, self.clock().isoformat(timespec="seconds"))
        log.info("analysis started (%s), brief %d characters", trigger, len(text))
        return None

    async def collect(self, isins):
        """The report of the running analysis once it is done, else None."""
        run = self.running()
        if run is None or self.api is None:
            return None
        now, report, cost = self.clock(), None, 0.0
        late = now - datetime.fromisoformat(run["started_at"]) > TIMEOUT
        try:
            status, cost = await self.api.status(run["conversation"])
            if status not in DONE:
                if not late:
                    return None
                await self.api.stop(run["conversation"])
                result = "timeout"
            else:
                report = validate(await self.api.answer(run["conversation"]), isins)
                result = "done"
        except ReportError as e:
            log.warning("report refused: %s", e)
            result = "refused"
        except Exception as e:  # noqa: BLE001 - try again until it is late
            log.warning("analysis not readable: %s", type(e).__name__)
            if not late:
                return None
            result = "lost"
        self.store.finish_report(run["id"], result, now.isoformat(timespec="seconds"), cost, report)
        log.info("analysis %s, cost %.2f", result, cost)
        return report
