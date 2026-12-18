# The assistant in the browser

A page of its own for the assistant, reachable from everywhere: written conversations first, and
talking with the HUD of the Android apps. It runs on a server, not at home.

```
browser ──https──> reverse proxy ──> webgate ──TCP on localhost──> assistant (core/, JARVIS_BOARD=web)
                                     passkeys                      OpenAI; the home over the home gateway
```

| Part | File | What it does |
|---|---|---|
| Page | `static/` | Plain ES modules, no build step: `app.js` (sign-in, conversations, chat), `markdown.js`, `passkey.js`, `voice.js` and `worklet.js` (microphone, loudspeaker) |
| HUD | `../android/shared/src/main/assets` | The Android apps' page in a frame, served under `/hud/`; not copied |
| Gateway | `core/cmd/webgate`, `core/internal/webgate` | The only part the internet reaches: passkeys and sessions (`auth.go`), joins pages and assistant (`hub.go`), serves the files (`server.go`) |
| Confirmations | `core/internal/approval` | Doors, alarm, messages …: only after a click (below) |
| Chat | `core/internal/webchat` | Several conversations per person with title and history; the answer as it is written, stop, files |
| Board | `core/cmd/assistant/webboard.go` | The assistant's side of the gateway; its lines are described there |
| Server | `server/` | `install.sh`, the services, nginx' site, which keys go to the server |
| Stand-in | `core/cmd/webdemo` | A played assistant for trying out the page: no keys, no costs |

## How it behaves

- **Conversations** lie in `webchat/` in the assistant's state directory, at most 300 per person. One
  that was quiet for a while goes to the shared memory like a conversation at a speaker, and can still
  be continued. Deleting one removes the history, not what the assistant remembered from it.
- **Context** is OpenAI's thread (`previous_response_id`). After a stopped or failed answer, or when OpenAI no
  longer has the thread, the next message carries the last messages along. A question is repeated by
  itself only if no tool has run yet: nothing is sent or switched twice.
- **Files** up to 8 MB; pictures are scaled down in the browser, which also drops the place they were
  taken at. Only a preview is kept.
- **Talking** uses the phone's rules: tap to talk and to end, hold for push to talk. One page at a
  time has the conversation; a second one takes it over. Closing the page ends it. There is no wake word.
- The assistant in the browser is never the household's primary and never takes the landline.

**Voice profiles.** Above the hologram one chooses the speech model (GPT Live, Gemini Duplex, Gemini Live) and its
voice for a tapped conversation, from the next one on ([16-assistant.md](../echo/docs/16-assistant.md#voice-profiles));
the assistant keeps the choice. "Probe hören" plays the voice (`static/voices/`) and goes on with the next one chosen.
The third choice is the pace: how soon GPT Live answers in a pause, how much Duplex chimes in.
Holding the button stays push to talk with its own model. The browser's echo cancellation lets Duplex hear the user
while it speaks.

## What waits for a click

Doors, gates, locks and the alarm, calls, messages and mails to others, tasks that run at home later, automations,
people and connected services are done only after a click on the page. Whoever gets a text in front of the model (a
mail, a web page) must not be able to open a door with it, so nothing of this is the model's decision:

- `tools.Registry.Approve` stands before every tool call, also those of background runs and those another device
  carries out; `core/internal/approval` decides (`policy.go`) and waits (`approval.go`, two minutes).
- What the card shows is made from the call's arguments. A link or a hidden part of a mail is shown as it is
  written; what is cut is said to be cut.
- Only tools on a list go without. A new tool, a connected service's or a script of the house is asked, and a test
  wants a decision for every tool in the code.
- Switching in the house is compared with Home Assistant's list of devices: a lamp by name goes at once, "everything in the
  hall" is asked when the house has a lock. An unknown name (an alias) or no list: asked. A switch or scene counts as a
  door by its name only, so a garage door behind a switch needs "Tor", "Garage" or the like in it.
- The quick way for spoken home commands (`home.go`) is off here: Home Assistant would carry out any sentence.
- Without a click: reading, the person's own calendar, contacts, to-dos and memory, messages to themselves,
  music, announcements, the printer. The server's own console (`jarvis ctl`) is not asked.

## Signing in

With a passkey only. A new device is let in with an eight-digit code that the assistant sends to the
owner by Telegram: valid 10 minutes, 5 tries, 5 codes an hour, and only in the browser that asked for
it. A session ends after 30 days without use, at the latest after 180. "Geräte" lists the passkeys; removing
one closes its open pages at once.

What protects the page:

- The gateway holds no keys of the household. It sets the person of every request from the session;
  whatever the page claims is dropped.
- Cookies are `__Host-`, `HttpOnly`, `SameSite=Strict`; requests of other pages and for other host names are refused;
  only hashes of the session tokens are stored.
- The chat page loads nothing from elsewhere (Content Security Policy). An answer can carry text from a mail or a
  web page, and a picture's address in it would be a way out for the conversation: pictures in answers
  are shown as links.

Not there yet: a daily cost limit, and access for further people.

## On a server

```sh
services/home-gateway/make_certs.sh local/home-gateway web   # its own certificate for the way home
# put "web" on DEVICES in local/home-gateway/gateway.env, then:
services/home-gateway/install.sh pi
devices/web/server/install.sh --secrets --site               # later, for an update: without options
```

The values are in `local/web/web.env` (git-ignored; what it needs stands in `install.sh`). How it is set up there:

- Two services with a user each. `assistant-gate` is what the internet reaches, through nginx: it can read no keys
  and has no way out of the machine. `assistant-web` is the assistant; the two meet at a Unix socket
  (`/run/assistant-gate/core.sock`) that no other user may open.
- No port is open besides nginx' 80 and 443. The link between the Echos (PEER_PORT) does not listen here:
  `peer.Service.Quiet`; the primary at home is called over the home gateway.
- `server_secrets.py` names the keys that go there; everything else stays at home. They lie in
  `/etc/assistant-web/secrets.json`, readable by root only. Whoever gets hold of the server has them, so a
  server that is no longer trusted: take `web` off `DEVICES` (it loses the house at once), then renew the keys.
- The primary's logins (Google, connected services) are taken over, the mirror of its whole state is not kept here.
  A copy of the long-term memory, restored from the backup as on every device, does lie in `/var/lib/assistant-web`.
  In Home Assistant the page is no device.
- `install.sh` keeps the version before and goes back to it when the new one does not come up.
- Log: `journalctl -u assistant-web -u assistant-gate`; console: `/opt/assistant-web/current/assistant -ctl
  /run/assistant-web/ctl.sock ctl status`, as root.

## Running it by hand

```sh
cd core
go build ./cmd/webgate ./cmd/assistant
webgate -listen 127.0.0.1:8140 -core 127.0.0.1:47160 -origin https://assistant.example.org -state <dir> \
  -web ../devices/web/static -hud ../devices/android/shared/src/main/assets
JARVIS_BOARD=web JARVIS_AUDIO=127.0.0.1:47160 assistant -secrets <file> -settings <file> -ctl <socket>
```

- `-core` (an address or a Unix socket's path) must never be reachable from outside: whoever connects there is the assistant.
- `-origin` is the exact address in the browser; passkeys are bound to its host name. Without
  https only `localhost` works. The reverse proxy passes on `Host` and WebSockets (`/ws`) and takes
  messages of 12 MB.
- Settings: `state_dir`, `run_dir`, `room`, and a higher `memory_limit_mb` than the Echo's 96: a file of 8 MB is held
  several times in memory while it is sent.
- `-log-code` writes the sign-in code to the log, when no messenger is set up.

## Tests

`go test ./internal/webgate ./internal/webchat` covers sign-in (with a software passkey), sessions, the lines
between page and assistant, and the conversations. The page itself:

```sh
cd devices/web/tests
npm install && npx playwright-core install chromium
npm test
```

It builds the gateway and the stand-in, and runs sign-in, chat, Markdown with injection attempts, files,
stop, a second page, voice with a played microphone and the phone's layout in Chromium. The
screenshots' folder is printed at the end. Not covered: a real loudspeaker's echo in the microphone,
Safari and Firefox.
