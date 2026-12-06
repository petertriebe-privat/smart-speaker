"""Hints from the depot watch to the assistant, through Home Assistant (#53).

The server calls a Home Assistant script with a token of a non-admin user (it may call services but
not fire events). The script turns the hint into the assistant's event: urgent ones into a
`jarvis_task` (the assistant tells the admin at once, by Telegram), the others into a
`jarvis_suggestion`. A script like this one (called with script.turn_on and variables):

  sequence:
    - if: [{condition: template, value_template: '{{ urgent | default(false) | bool(false) }}'}]
      then: [{event: jarvis_task, event_data: {title: Depot, deliver: telegram,
              instruction: "Depot hint: {{ text }}"}}]
      else: [{event: jarvis_suggestion, event_data: {key: '{{ key }}', kind: '{{ kind }}', text: '{{ text }}',
              hours: '{{ hours | default(24) | int(24) }}'}}]

Environment: HA_URL (the Home Assistant base URL), HA_TOKEN_FILE (default /run/secrets/ha_token),
HA_SCRIPT (default script.depot_hinweis). Without URL or token the hints are only logged.
"""

import json
import logging
import os
from datetime import datetime, timedelta
from pathlib import Path

log = logging.getLogger("portfolio.notify")

REPEAT_AFTER = timedelta(hours=12)  # the same hint (key) at most this often
KEEP = timedelta(days=62)  # sent.json forgets older keys


async def httpx_post(url, token, body):
    import httpx
    async with httpx.AsyncClient(timeout=15) as client:
        r = await client.post(url, json=body, headers={"Authorization": f"Bearer {token}"})
        r.raise_for_status()


class HomeAssistant:
    def __init__(self, url, token, script="script.depot_hinweis", post=httpx_post):
        self.url, self.token, self.script, self.post = url.rstrip("/"), token, script, post

    async def hint(self, key, kind, text, urgent=False, hours=24):
        await self.post(f"{self.url}/api/services/script/turn_on", self.token, {
            "entity_id": self.script,
            "variables": {"key": key, "kind": kind, "text": text, "urgent": bool(urgent), "hours": int(hours)}})

    @classmethod
    def from_env(cls):
        url = os.environ.get("HA_URL", "")
        try:
            token = Path(os.environ.get("HA_TOKEN_FILE", "/run/secrets/ha_token")).read_text(encoding="utf-8").strip()
        except OSError:
            token = ""
        if not url or not token:
            return None
        return cls(url, token, os.environ.get("HA_SCRIPT", "script.depot_hinweis"))


class Notifier:
    """Sends a hint unless the same key went out within REPEAT_AFTER; sent.json keeps the times."""

    def __init__(self, path, target, clock):
        self.path, self.target, self.clock = Path(path), target, clock

    def _sent(self):
        try:
            return json.loads(self.path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return {}

    async def send(self, key, kind, text, urgent=False, hours=24, repeat_after=REPEAT_AFTER):
        """True if sent."""
        sent = self._sent()
        last = sent.get(key)
        if last and self.clock() - datetime.fromisoformat(last) < repeat_after:
            return False
        if self.target is None:
            log.info("hint (no Home Assistant configured) %s: %s", key, text)
            return False
        try:
            await self.target.hint(key, kind, text, urgent, hours)
        except Exception as e:  # noqa: BLE001 - a hint must never break the push
            log.warning("hint %s failed: %s", key, type(e).__name__)
            return False
        sent[key] = self.clock().isoformat(timespec="seconds")
        self._write({k: t for k, t in sent.items() if self.clock() - datetime.fromisoformat(t) < KEEP})
        log.info("hint sent: %s", key)
        return True

    def forget(self, key):
        """The cause is gone (e.g. logged in again): the next occurrence is reported at once."""
        sent = self._sent()
        if sent.pop(key, None) is not None:
            self._write(sent)

    def _write(self, sent):
        tmp = self.path.with_suffix(".tmp")
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(sent, f)
        os.replace(tmp, self.path)
