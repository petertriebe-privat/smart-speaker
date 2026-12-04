# Depot watch (Trade Republic, read only)

Keeps an eye on a Trade Republic depot for the assistant: fetches the holdings rarely, values them
with public quotes and pushes alerts to the assistant as Home Assistant events. Plan, design and
state: issue #53; strategies and orders after confirmation: #54.

Trade Republic has no official API. Access goes through [pytr](https://github.com/pytr-org/pytr),
pinned in `requirements.txt`. Using it may be against Trade Republic's terms.

## State

| Step | |
|---|---|
| 1. Read-only access and login (`tr_source.py`) | done |
| 2. Snapshot and valuation | open |
| 3. Public quotes | open |
| 4. MCP server, container | open |
| 5. Rules and alerts as Home Assistant events | open |
| 6. Drive copy | open |
| 7. Core: suggestion event, mail trigger | open |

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

## Tests

```
pip install -r requirements.txt
python -m unittest -v test_tr_source
```

Offline: fake HTTP and websocket, no account.
