"""What the depot analysis remembers (#53, #54), in one SQLite file in the state dir: daily closes and
macro series, the prices of each quote round, relevant news, forecasts with their outcome, the
analyst's reports. Nothing here comes from the Trade Republic session but ISINs and weights."""

import json
import os
import sqlite3
from pathlib import Path

SCHEMA = """
CREATE TABLE IF NOT EXISTS prices(series TEXT, day TEXT, close REAL, PRIMARY KEY(series, day)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS ticks(at TEXT, series TEXT, price REAL, PRIMARY KEY(at, series)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS news(id TEXT PRIMARY KEY, at TEXT, source TEXT, kind TEXT, title TEXT, text TEXT,
  link TEXT, themes TEXT, isins TEXT, score INTEGER);
CREATE INDEX IF NOT EXISTS news_at ON news(at);
CREATE TABLE IF NOT EXISTS forecasts(made_on TEXT, source TEXT, horizon INTEGER, p_up REAL, low REAL, mid REAL,
  high REAL, weights TEXT, due TEXT, actual REAL, PRIMARY KEY(made_on, source, horizon));
CREATE TABLE IF NOT EXISTS reports(id INTEGER PRIMARY KEY, conversation TEXT, trigger TEXT, started_at TEXT,
  finished_at TEXT, status TEXT, cost REAL, report TEXT);
CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY, value TEXT);
"""


class Store:
    def __init__(self, path):
        path = Path(path)
        if not path.exists():
            os.close(os.open(path, os.O_WRONLY | os.O_CREAT, 0o600))
        self.db = sqlite3.connect(path)
        self.db.row_factory = sqlite3.Row
        self.db.executescript(SCHEMA)

    def close(self):
        self.db.close()

    def _rows(self, sql, args=()):
        return [dict(r) for r in self.db.execute(sql, args)]

    # --- small values ---

    def get(self, key, default=None):
        r = self.db.execute("SELECT value FROM meta WHERE key=?", (key,)).fetchone()
        return json.loads(r[0]) if r else default

    def set(self, key, value):
        with self.db:
            self.db.execute("INSERT OR REPLACE INTO meta VALUES(?,?)", (key, json.dumps(value)))

    # --- series ---

    def save_prices(self, series, days):
        """days: {"YYYY-MM-DD": close}."""
        with self.db:
            self.db.executemany("INSERT OR REPLACE INTO prices VALUES(?,?,?)",
                                [(series, d, float(c)) for d, c in days.items()])

    def prices(self, series, since=""):
        return {r[0]: r[1] for r in self.db.execute(
            "SELECT day, close FROM prices WHERE series=? AND day>=? ORDER BY day", (series, since))}

    def last(self, series, n=1):
        """The n latest (day, value), newest first."""
        return [tuple(r) for r in self.db.execute(
            "SELECT day, close FROM prices WHERE series=? ORDER BY day DESC LIMIT ?", (series, n))]

    # --- ticks ---

    def save_ticks(self, at, prices, keep_since):
        with self.db:
            self.db.executemany("INSERT OR REPLACE INTO ticks VALUES(?,?,?)", [(at, s, p) for s, p in prices.items()])
            self.db.execute("DELETE FROM ticks WHERE at<?", (keep_since,))

    def ticks_before(self, at, oldest):
        """Each series' last price at or before `at`, not older than `oldest`."""
        return {r[0]: r[1] for r in self.db.execute(
            "SELECT series, price, MAX(at) FROM ticks WHERE at<=? AND at>=? GROUP BY series", (at, oldest))}

    # --- news ---

    def add_news(self, item):
        """True if it is new."""
        with self.db:
            return self.db.execute("INSERT OR IGNORE INTO news VALUES(?,?,?,?,?,?,?,?,?,?)", (
                item["id"], item["at"], item["source"], item["kind"], item["title"], item["text"], item["link"],
                json.dumps(item["themes"]), json.dumps(item["isins"]), item["score"])).rowcount == 1

    def news(self, since, limit=500, kinds=()):
        sql, args = "SELECT * FROM news WHERE at>=?", [since]
        if kinds:
            sql += f" AND kind IN ({','.join('?' * len(kinds))})"
            args += kinds
        rows = self._rows(sql + " ORDER BY score DESC, at DESC LIMIT ?", [*args, limit])
        for r in rows:
            r["themes"], r["isins"] = json.loads(r["themes"]), json.loads(r["isins"])
        return rows

    def drop_news(self, before):
        with self.db:
            self.db.execute("DELETE FROM news WHERE at<?", (before,))

    # --- forecasts ---

    def add_forecast(self, made_on, source, horizon, p_up, weights, due, low=None, mid=None, high=None):
        with self.db:
            self.db.execute("INSERT OR IGNORE INTO forecasts VALUES(?,?,?,?,?,?,?,?,?,NULL)",
                            (made_on, source, horizon, p_up, low, mid, high, json.dumps(weights), due))

    def due_forecasts(self, day):
        rows = self._rows("SELECT * FROM forecasts WHERE actual IS NULL AND due<=?", (day,))
        for r in rows:
            r["weights"] = json.loads(r["weights"])
        return rows

    def resolve(self, f, actual):
        with self.db:
            self.db.execute("UPDATE forecasts SET actual=? WHERE made_on=? AND source=? AND horizon=?",
                            (actual, f["made_on"], f["source"], f["horizon"]))

    def resolved(self):
        return self._rows("SELECT * FROM forecasts WHERE actual IS NOT NULL ORDER BY made_on")

    # --- the analyst's reports ---

    def start_report(self, conversation, trigger, at):
        with self.db:
            self.db.execute("INSERT INTO reports(conversation, trigger, started_at, status, cost) VALUES(?,?,?,?,0)",
                            (conversation, trigger, at, "running"))

    def finish_report(self, id_, status, at, cost, report=None):
        with self.db:
            self.db.execute("UPDATE reports SET status=?, finished_at=?, cost=?, report=? WHERE id=?",
                            (status, at, cost, json.dumps(report) if report else None, id_))

    def reports(self, since="", status=None):
        rows = self._rows("SELECT * FROM reports WHERE started_at>=? ORDER BY id DESC", (since,))
        for r in rows:
            r["report"] = json.loads(r["report"]) if r["report"] else None
        return [r for r in rows if status is None or r["status"] == status]
