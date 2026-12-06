# Depot watch (Trade Republic, read only)

Keeps an eye on a Trade Republic depot for the assistant: fetches the holdings rarely, values them
with public quotes and pushes alerts to the assistant as Home Assistant events. Plan, design and
state: issue #53; strategies and orders after confirmation: #54.

Trade Republic has no official API. Access goes through [pytr](https://github.com/pytr-org/pytr),
pinned in `requirements.txt`. Using it may be against Trade Republic's terms.

## Parts

| Where | Files | Does |
|---|---|---|
| Raspberry Pi (home) | `tr_source.py`, `snapshot.py`, `cli.py`, `install.sh`, `systemd/` | the Trade Republic session; fetches the holdings four times on weekdays and twice on weekends and pushes a snapshot (no cookies, no account numbers) to the server; `portfolio-watch` completes logins requested through the assistant and resumes the session every two hours |
| Server (VPS) | `server.py`, `quotes.py`, `valuation.py`, `snapshot.py`, `notify.py`, `rules.py`, `Dockerfile` | checks and keeps the snapshots, quotes from Lang & Schwarz and CoinGecko every 15 min, the valuation, MCP tools `portfolio_overview`, `portfolio_positions`, `portfolio_history`, `portfolio_login_start`, `portfolio_login_code`; hints to the assistant through Home Assistant |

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
# /opt/portfolio on the server: Dockerfile and the four .py files in src/, then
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
    env_file: portfolio.env     # PORTFOLIO_PUSH_TOKEN, PORTFOLIO_READ_TOKEN, HA_URL
    volumes:
      - ./data:/data
      - ./ha_token:/run/secrets/ha_token:ro   # owner 10001, 0400: the depot user's token
    mem_limit: 192m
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
python -m unittest -v test_tr_source test_portfolio test_cli
```

Offline: fake HTTP, websocket and quote sources, no account.
