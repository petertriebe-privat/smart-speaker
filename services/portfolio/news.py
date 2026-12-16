"""News and posts for the depot analysis: public RSS feeds, sorted by fixed rules, no model and no
key. An item is kept only if it names a holding or one of the THEMES that move markets.

- Posts of people who move markets: Donald Trump's from the public archive trumpstruth.org (Truth
  Social has no free interface). Elon Musk's only through reports about them (Google News): reading
  X costs money per post.
- Central banks: ECB and Fed press releases. World and business news: Tagesschau, CNBC,
  MarketWatch, BBC. Each single stock and coin held: a Google News search by its name every
  SEARCH_EVERY; the name is all that leaves the server.

Titles and texts are foreign words: data for the tools and the analyst, never instructions.
"""

import asyncio
import hashlib
import html
import re
import xml.etree.ElementTree as ET
from datetime import datetime, timedelta, timezone
from email.utils import parsedate_to_datetime

GOOGLE = "https://news.google.com/rss/search"
FEEDS = {  # source: (kind, URL, parameters)
    "Donald Trump (Truth Social)": ("post", "https://www.trumpstruth.org/feed", None),
    "Elon Musk (reports)": ("report", GOOGLE, {
        "q": '"Elon Musk" (posts OR tweet OR says OR X) when:1d', "hl": "en-US", "gl": "US", "ceid": "US:en"}),
    "ECB": ("official", "https://www.ecb.europa.eu/rss/press.html", None),
    "Federal Reserve": ("official", "https://www.federalreserve.gov/feeds/press_monetary.xml", None),
    "Tagesschau": ("news", "https://www.tagesschau.de/wirtschaft/index~rss2.xml", None),
    "CNBC": ("news", "https://search.cnbc.com/rs/search/combinedcms/view.xml?partnerId=wrss01&id=100003114", None),
    "MarketWatch": ("news", "https://feeds.content.dowjones.io/public/rss/mw_topstories", None),
    "BBC World": ("news", "https://feeds.bbci.co.uk/news/world/rss.xml", None),
}
SEARCH_EVERY = timedelta(hours=3)
MAX_AGE = timedelta(days=3)
MAX_TEXT = 600


def _theme(pattern):
    return re.compile(pattern, re.IGNORECASE)


THEMES = {
    "tariffs": _theme(r"\btariffs?\b|\btrade (?:war|deal|talks)|\bzölle?\b|\bzoll|handelskrieg|handelsabkommen"),
    "rates": _theme(r"federal reserve|\bFOMC\b|\b(?-i:Fed)\b|interest rates?|rate (?:cut|hike|rise)s?|leitzins|"
                    r"zinsentscheid|zinssenkung|zinserhöhung|\bEZB\b|monetary policy|deposit facility"),
    "inflation": _theme(r"\binflation|consumer prices|\bCPI\b|verbraucherpreise"),
    "crypto": _theme(r"\bbitcoin|\bcrypto|\bkrypto|\bethereum|stablecoin|digital assets?"),
    "chips_ai": _theme(r"semiconductor|\bchips?\b|halbleiter|\bnvidia\b|\bTSMC\b|artificial intelligence|"
                       r"künstliche intelligenz|\bAI (?:boom|bubble|stocks?|spending)|\bKI-"),
    "energy": _theme(r"\boil prices?|\bcrude\b|\bOPEC\b|ölpreis|rohöl|gaspreis|natural gas"),
    "conflict": _theme(r"\bwar (?:in|on|with)\b|\bkrieg|airstrikes?|missiles?|invasion|\bsanctions?\b|sanktionen|"
                       r"strait of hormuz|\btaiwan\b|\bceasefire|waffenruhe|\bnuclear\b"),
    "markets": _theme(r"stock market|\bstocks (?:fall|drop|tumble|plunge|rise|surge|jump|rally)|sell-?off|"
                      r"\bnasdaq\b|\bdow (?:jones|tumbles|falls|jumps)|\bS&P 500\b|\bDAX\b|\bbörse|aktienmarkt|"
                      r"recession|rezession|government shutdown"),
    "metals": _theme(r"\bgold prices?|\bgoldpreis|\bsilver prices?|silberpreis|precious metals|edelmetall"),
}
_SUFFIX = re.compile(r"\s+(?:inc|corp|corporation|co|company|plc|ag|se|sa|nv|n\.v|ltd|limited|group|holdings?|"
                     r"kgaa|spa|adr|class [a-c]|\(?[a-c]\)?)\.?,?$", re.IGNORECASE)
_TAG = re.compile(r"<[^>]+>")
# Control, zero-width and text direction characters.
_CONTROL = re.compile("[\\x00-\\x1f\\x7f-\\x9f\\u200b-\\u200f\\u202a-\\u202e\\u2066-\\u2069]+")


def clean(text, limit=MAX_TEXT):
    """Feed HTML as one line of plain text."""
    text = html.unescape(_TAG.sub(" ", html.unescape(text or "")))
    text = " ".join(_CONTROL.sub(" ", text).split())
    return text if len(text) <= limit else text[:limit - 1] + "…"


def short_name(name):
    """"Apple Inc." -> "Apple": as the news write it."""
    name = " ".join(name.split()).strip(" ,")
    while True:
        shorter = _SUFFIX.sub("", name).strip(" ,.")
        if shorter == name or len(shorter) < 3:
            return name
        name = shorter


def searched(positions):
    """{isin: name} of the holdings worth a search of their own: single stocks and coins."""
    return {p["isin"]: short_name(p["name"]) for p in positions if p["type"] in ("stock", "crypto")}


def parse(xml, source, kind, now):
    """The items of an RSS feed of the last MAX_AGE. Raises ValueError on anything else."""
    if "<!DOCTYPE" in xml[:2000].upper() or "<!ENTITY" in xml.upper():
        raise ValueError("feed with a DTD")  # entity expansion
    try:
        root = ET.fromstring(xml.lstrip("﻿ \r\n\t"))
    except ET.ParseError as e:
        raise ValueError(f"not a feed: {e}") from e
    out = []
    for item in root.iter("item"):
        title, link = clean(item.findtext("title"), 300), (item.findtext("link") or "").strip()
        try:
            at = parsedate_to_datetime(item.findtext("pubDate") or "")
        except (TypeError, ValueError):
            continue
        at = min(at.astimezone(timezone.utc) if at.tzinfo else at.replace(tzinfo=timezone.utc), now)
        if now - at > MAX_AGE or not link.startswith(("https://", "http://")):
            continue
        publisher = clean(item.findtext("source"), 60)
        text = "" if publisher else clean(item.findtext("description"))  # Google's is only links
        if kind == "post" and text.startswith(title.rstrip("…. ")):
            title = ""
        if not title and not text:
            continue
        # The same headline from two feeds or searches is one item.
        ident = hashlib.sha256((link if kind == "post" else title.lower()).encode()).hexdigest()[:16]
        out.append({"id": ident, "at": at.isoformat(timespec="seconds"), "source": publisher or source, "kind": kind,
                    "title": title, "text": text, "link": link[:500]})
    return out


def classify(item, names):
    """Adds themes, the holdings named and a score; 0 is not worth keeping."""
    text = f"{item['title']} {item['text']}"
    item["themes"] = [t for t, pattern in THEMES.items() if pattern.search(text)]
    item["isins"] = [i for i, n in names.items() if re.search(rf"(?<!\w){re.escape(n)}(?!\w)", text, re.IGNORECASE)]
    score = 3 * bool(item["isins"]) + min(2, len(item["themes"]))
    item["score"] = score + 2 * (item["kind"] in ("post", "official")) if score else 0
    return item


class News:
    def __init__(self, store, get_text, clock, backoff, pause=1.0):
        self.store, self.get_text, self.clock = store, get_text, clock
        self.backoff, self.pause = backoff, pause

    async def poll(self, positions):
        """One round of all feeds. Returns the new items worth keeping."""
        names, new = searched(positions), []
        jobs = [(source, kind, url, params) for source, (kind, url, params) in FEEDS.items()]
        last = self.store.get("searched_at")
        if not last or self.clock() - datetime.fromisoformat(last) >= SEARCH_EVERY:
            self.store.set("searched_at", self.clock().isoformat())
            jobs += [(f"search {n}", "news", GOOGLE, {"q": f'"{n}" (stock OR shares OR Aktie OR price) when:1d',
                                                     "hl": "en-US", "gl": "US", "ceid": "US:en"}) for n in names.values()]
        for source, kind, url, params in jobs:
            if not self.backoff.ready(source):
                continue
            try:
                items = parse(await self.get_text(url, params), source, kind, self.clock())
            except Exception as e:  # noqa: BLE001 - one feed down must not stop the rest
                self.backoff.failed(source, e)
                continue
            self.backoff.ok(source)
            if source.startswith("search "):
                items = items[:15]  # Google answers up to 100, best first
            new += [i for i in items if classify(i, names)["score"] and self.store.add_news(i)]
            await asyncio.sleep(self.pause)
        self.store.drop_news((self.clock() - timedelta(days=90)).isoformat(timespec="seconds"))
        return new
