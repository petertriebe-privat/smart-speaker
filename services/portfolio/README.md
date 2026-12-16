# Depot watch (Trade Republic, read only)

Keeps an eye on a Trade Republic depot for the assistant: fetches the holdings rarely, values them
with public quotes, analyses them (risk, projection, news, an analyst agent) and pushes alerts to the
assistant as Home Assistant events. Plan, design and
state: issue #53; strategies and orders after confirmation: #54.

Trade Republic has no official API. Access goes through [pytr](https://github.com/pytr-org/pytr),
pinned in `requirements.txt`. Using it may be against Trade Republic's terms.

## Parts

| Where | Files | Does |
|---|---|---|
| Raspberry Pi (home) | `tr_source.py`, `snapshot.py`, `cli.py`, `install.sh`, `systemd/` | the Trade Republic session; fetches the holdings four times on weekdays and twice on weekends and pushes a snapshot (no cookies, no account numbers) to the server; `portfolio-watch` completes logins requested through the assistant and resumes the session every two hours |
| Server (VPS) | `server.py`, `quotes.py`, `valuation.py`, `snapshot.py`, `notify.py`, `rules.py`, `Dockerfile` | checks and keeps the snapshots, quotes from Lang & Schwarz and CoinGecko every 15 min, the valuation, MCP tools `portfolio_overview`, `portfolio_positions`, `portfolio_history`, `portfolio_login_start`, `portfolio_login_code`; hints to the assistant through Home Assistant |
| Server, analysis | `research.py`, `market.py`, `analysis.py`, `news.py`, `analyst.py`, `analyst.md`, `store.py` | daily market data, figures and projection, news and posts, the analyst's runs in OpenHands; MCP tools `portfolio_analysis`, `portfolio_projection`, `portfolio_news`, `portfolio_assessment` ("Analysis" below) |

The server never holds the session: nothing there, the OpenHands agents included, can trade.

## State

| Step | |
|---|---|
| 1. Read-only access and login (`tr_source.py`) | done |
| 2. Snapshot and valuation (`snapshot.py`, `valuation.py`) | done |
| 3. Public quotes (`quotes.py`) | done |
| 4. Push from the Pi, server with reading tools | done |
| 5. Rules and alerts as events | done: generic rules (`rules.py`), a lost session, login through the assistant; the strategy's rules come with #54 |
| 6. Drive copy | open |
| 7. Core: suggestion event, mail trigger | suggestion event done (`<slug>_suggestion`); mail trigger open |

## Quotes

Lang & Schwarz (the exchange Trade Republic trades on: same prices, EUR, previous close) for
stocks, ETFs, funds and bonds; CoinGecko for crypto. Unofficial website endpoints; Yahoo Finance
answered 429 too often. Each ISIN's source is found once (`mapping.json`) and compared with Trade
Republic's own price whenever a fresh snapshot arrives: more than 5 % off and the source is not
used, the position keeps Trade Republic's last price and `portfolio_overview` says so.

## Analysis

After each quote round `research.py` goes on: market data once a day (after 05:00), news every 15
minutes, forecasts each weekday, the analyst when it is due. Everything it remembers is in
`research.db` in the state dir. All sources are public and free, without a key:

| What | Source | Requests |
|---|---|---|
| daily closes of holdings, world stocks, S&P 500, DAX, gold, silver, US bonds, overnight rate | Lang & Schwarz, back to the listing | one per series and day |
| daily closes of coins in EUR | Binance public data, else CoinGecko (one year) | one per coin and day |
| deposit rate, euro yields, EUR/USD | ECB Data Portal | 4 a day |
| US yields, Fed funds rate, VIX | FRED CSV export (an honest user agent; it refuses a faked browser) | 4 a day |
| Trump's posts | trumpstruth.org, a public archive | every 15 min |
| ECB, Fed, Tagesschau, CNBC, MarketWatch, BBC World; reports on Elon Musk | RSS, Google News | every 15 min |
| news on each single stock and coin held | Google News search by name | every 3 h |

A source that fails is left alone for 15 minutes, doubling up to a day; after HTTP 429 at least six
hours. Not used: X (reading costs $0.005 per post), Truth Social's own interface (for trading firms),
GDELT (one request per 5 seconds; a candidate for more world news).

**Figures** (`analysis.py`, standard library only, computed, no model). The basis is the daily return
today's weights would have had; a day counts if enough of the depot existed. From it: volatility,
worst fall, bad day and month, beta, share of risk and trend per position, past crises replayed,
comparison with the benchmarks, sensitivity to US yields.

**Projection.** Months are drawn as whole blocks of 21 trading days from that history, so crashes and
common moves stay. The history's average return is taken out and replaced by an assumption: ECB deposit
rate + beta x 4.5 % equity premium, because past averages say little about the future and a depot of
past winners would promise too much. Inflation 2 %. Both in `assumptions.json`, e.g.
`{"equity_premium": 0.04, "inflation": 0.02}`. Without cash, distributions, taxes and fees.

**Calibration.** The same method is run for every past month with only the data known then. The factor
that would have made the 80 % range right widens or narrows the range now (0.7 to 1.6). With a test
depot (2026-12-16: World ETF, three large stocks, Bitcoin) the range was right in 65 % of 60 months without
it and in 81 % with it. The factor comes from one-month forecasts; for long horizons it is an
assumption on the careful side.

**Track record.** Each weekday the statistics' forecasts for 5, 21 and 63 trading days are written down, and
the analyst's chance for 21 days with each of its reports; when their time is up they are compared with what
the same weights did. `brier` (0 perfect, 0.25 a coin toss) and the hits of the 80 % range are in
`portfolio_analysis` and go to the analyst. Forecasts of neighbouring days overlap, so it takes many months until a
difference between the two means something. This is what improvements are measured with.

**News** (`news.py`) are kept for 90 days if fixed rules find a holding's name or a theme (tariffs, rates,
inflation, crypto, chips_ai, energy, conflict, markets, metals). A post alone is no hint: most do not
move anything. Only when the depot moves 1 % or a large position 4 % within three hours after a post or a
central bank release, the assistant gets one, which says that the cause is not known.

**The analyst** (`analyst.py`, its instructions in `analyst.md`) is **not in use yet**: without
`OPENHANDS_KEY` it stays off and everything else works. Its OpenHands profile `Finance` is missing here;
its first start filled the server's memory (16.12.2026, `services/server-watch`), so it comes back only with
limits for memory and processes. Planned: an OpenHands agent, weekdays
06:30, Sundays 18:00, after a strong move following a post, and when the user asks. It gets the figures and news in
percent, no amounts, checks them on the web and answers in a fixed form, which is checked before it is
kept. It reads strangers' words, so its OpenHands profile may only search and read the web. No buy or sell advice (#54).
Limits in `analyst.json`, defaults: `{"enabled": true, "runs_per_day": 2, "runs_per_month": 35,
"cost_per_month": 15, "free_memory_mb": 900}`; the cost is OpenHands' figure in USD, with a subscription only
a measure of use.

To extend: a benchmark or macro series is a line in `market.py`, a feed or theme one in `news.py`.

## Read only

A Trade Republic web session may trade and pay out; there is no read-only login. `tr_source.py`
enforces read only where every request of pytr leaves the process:

- HTTP: only login, session refresh, `GET /api/v2/auth/account` and the account relationships, on
  `api.traderepublic.com`;
- websocket: only `sub` of `compactPortfolioByType`, `accountPairs`, `cash`,
  `availableCashForPayout`, `portfolioStatus`, `instrument`, `ticker`;
- pytr's direct `requests` calls (payout, cost transparency): refused.

`test_tr_source.py` calls every method of pytr's api against fakes: each write is refused before
anything is sent, and a pytr update with a new method fails until it is classified.

## Login

`TRSource.start_login()` makes Trade Republic send a code to the user's app (the WAF token comes
from a headless Chromium); `submit_code()` completes it. The session cookies are kept in the
state dir (0600) and resumed while Trade Republic accepts them. HTTP 429 stops every request for
the time Trade Republic asks (three hours without `Retry-After`), also across restarts.

Credentials: a JSON file `{"phone": "+49…", "pin": "…"}` in `/run/secrets`, never in the
environment, a log or the repository.

## Login through the assistant

The Pi cannot be reached from the server, so `portfolio-watch` asks it (`GET /portfolio/login`)
every 20 s, every 3 s while a login waits for the code.

1. The Pi finds the session gone (the keep-alive, or a push) and reports `needs_login`; the server
   sends an urgent hint (below) and the assistant asks the admin by Telegram whether to log in.
2. `portfolio_login_start`: the Pi starts the login, Trade Republic sends a code to the app, the Pi
   reports `needs_code`. The login waits five minutes for the code (Trade Republic's own countdown
   of about 30 s is only the wait before the code may come by SMS).
3. `portfolio_login_code`: the code goes to the Pi (in the server's memory only, for five
   minutes), the Pi completes the login and pushes a fresh snapshot. A wrong code may be retried.

The tools wait up to 25 s for the Pi's answer. A login only reads, like every request of this
service (Read only).

`state/session.log` on the Pi has a line for each resume, loss and login: how long Trade Republic
keeps a web session (the first one lasted between 21 and 37 hours, with 12 to 16 hours without a
request in between).

## Hints to the assistant

`notify.py` calls a Home Assistant script with the token of a non-admin user (a non-admin may call
services but not fire events) and the variables `key`, `kind`, `text`, `urgent`. The script turns
an urgent hint into a `jarvis_task` delivered by Telegram, the others into a `jarvis_suggestion`
(the YAML is in `notify.py`), which the assistant's initiative weighs like its own ideas and
tells when it helps (Echo). The login hint is sent at most every 12 hours, again at once after a
login; a rule's hint once per key.

| Hint | Kind | When | Key (once per) |
|---|---|---|---|
| lost session | `login`, urgent | the Pi reports `needs_login` | 12 hours |
| a position moved | `depot_move` | ≥ 5 % today (crypto ≥ 10 % in 24 h), the position ≥ 1 % of the depot | position and trading day |
| the depot moved | `depot_day` | ≥ 3 % today | trading day |
| a move after a post | `depot_news` | Trump, the ECB or the Fed published something relevant and within 3 h the depot moved ≥ 1 % or a position (≥ 3 % of the depot) ≥ 4 % | post, at most 2 a day |
| the analyst | `depot_analysis` | its report says the user should hear it today | day |
| concentration | `depot_risk` | a single stock or crypto > 20 % of the depot | position and month |
| loss | `depot_risk` | a single stock or crypto ≥ 30 % below its buy-in | position and month |

No buy or sell advice yet: that needs the user's strategy (#54). The rules say nothing about
holdings older than 72 hours. Thresholds: `rules.json` in the state dir, e.g. `{"move_pct": 4}`
(the keys in `rules.DEFAULTS`).

## On the Raspberry Pi

No container: a Pi 3 has 1 GB and Chromium only runs for the seconds of a login.

```
cd ~/smart-speaker && git pull
sudo sh services/portfolio/install.sh            # user portfolio, /opt/portfolio, venv, Chromium
sudo -u portfolio /opt/portfolio/venv/bin/python /opt/portfolio/cli.py credentials
sudo -u portfolio /opt/portfolio/venv/bin/python /opt/portfolio/cli.py login
sudo -u portfolio /opt/portfolio/venv/bin/python /opt/portfolio/cli.py fetch
```

`status` shows whether the session can still be resumed, without sending a code. Over SSH, add
`-t` (`ssh -t <pi> sudo -u portfolio …`) so the prompts work. The timer's push and the watch share
the session under a lock (`state/session.lock`).

## On the server

```
# /opt/portfolio on the server: Dockerfile and the files it copies in src/, then
docker compose up -d --build
```

```yaml
services:
  portfolio:
    build: ./src
    image: portfolio:local
    container_name: portfolio
    restart: unless-stopped
    network_mode: host          # 127.0.0.1:8130, reached through nginx
    env_file: portfolio.env     # PORTFOLIO_PUSH_TOKEN, PORTFOLIO_READ_TOKEN, HA_URL, later OPENHANDS_KEY (the analyst)
    volumes:
      - ./data:/data
      - ./ha_token:/run/secrets/ha_token:ro   # owner 10001, 0400: the depot user's token
    mem_limit: 256m
```

nginx, next to the other MCP servers (the MCP SDK checks the host against DNS rebinding):

```
location ~ ^/portfolio/(mcp|snapshot|login)$ {
    proxy_pass http://127.0.0.1:8130;
    proxy_set_header Host 127.0.0.1:8130;
    proxy_http_version 1.1;
    proxy_buffering off;
    client_max_body_size 1m;
}
```

On the Pi, `/etc/portfolio/push.json` (owner `portfolio`, 0600): `{"url":
"https://<server>/portfolio/snapshot", "token": "<PORTFOLIO_PUSH_TOKEN>"}`, then `install.sh` again
enables the timer and the watch. The assistant: `connect_mcp_server` with name `depot`, the URL
`https://<server>/portfolio/mcp` and `PORTFOLIO_READ_TOKEN`, private (the admin only).

## Tests

```
pip install -r requirements.txt
python -m unittest -v test_tr_source test_portfolio test_cli test_research
```

Offline: fake HTTP, websocket and quote sources, no account.
