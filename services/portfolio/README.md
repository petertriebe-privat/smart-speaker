# Depot watch (Trade Republic, read only)

Keeps an eye on a Trade Republic depot for the assistant: fetches the holdings rarely, values them
with public quotes and pushes alerts to the assistant as Home Assistant events. Plan, design and
state: issue #53; strategies and orders after confirmation: #54.

Trade Republic has no official API. Access goes through [pytr](https://github.com/pytr-org/pytr),
pinned in `requirements.txt`. Using it may be against Trade Republic's terms.

## Parts

| Where | Files | Does |
|---|---|---|
| Raspberry Pi (home) | `tr_source.py`, `snapshot.py`, `cli.py`, `install.sh`, `systemd/` | the Trade Republic session; fetches the holdings four times on weekdays and twice on weekends and pushes a snapshot (no cookies, no account numbers) to the server |
| Server (VPS) | `server.py`, `quotes.py`, `valuation.py`, `snapshot.py`, `Dockerfile` | checks and keeps the snapshots, quotes from Lang & Schwarz and CoinGecko every 15 min, the valuation, MCP tools `portfolio_overview`, `portfolio_positions`, `portfolio_history` |

The server never holds the session: nothing there, the OpenHands agents included, can trade.

## State

| Step | |
|---|---|
| 1. Read-only access and login (`tr_source.py`) | done |
| 2. Snapshot and valuation (`snapshot.py`, `valuation.py`) | done |
| 3. Public quotes (`quotes.py`) | done |
| 4. Push from the Pi, server with reading tools | done |
| 5. Rules and alerts as events | open |
| 6. Drive copy | open |
| 7. Core: suggestion event, mail trigger | open |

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
`-t` (`ssh -t <pi> sudo -u portfolio …`) so the prompts work.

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
    env_file: portfolio.env     # PORTFOLIO_PUSH_TOKEN, PORTFOLIO_READ_TOKEN
    volumes: [./data:/data]
    mem_limit: 192m
```

nginx, next to the other MCP servers (the MCP SDK checks the host against DNS rebinding):

```
location ~ ^/portfolio/(mcp|snapshot)$ {
    proxy_pass http://127.0.0.1:8130;
    proxy_set_header Host 127.0.0.1:8130;
    proxy_http_version 1.1;
    proxy_buffering off;
    client_max_body_size 1m;
}
```

On the Pi, `/etc/portfolio/push.json` (owner `portfolio`, 0600): `{"url":
"https://<server>/portfolio/snapshot", "token": "<PORTFOLIO_PUSH_TOKEN>"}`, then `install.sh` again
enables the timer. The assistant: `connect_mcp_server` with name `depot`, the URL
`https://<server>/portfolio/mcp` and `PORTFOLIO_READ_TOKEN`, private (the admin only).

## Tests

```
pip install -r requirements.txt
python -m unittest -v test_tr_source test_portfolio
```

Offline: fake HTTP, websocket and quote sources, no account.
