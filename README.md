# smart-speaker

A voice assistant for the home that talks directly to OpenAI GPT Live: smart home through Home
Assistant, memory, phone calls, messages, Google services, music and the TV. It runs on one
device or on several that work together as one assistant.

| Device | Folder | Setup guide |
|---|---|---|
| M5Stack AtomS3R + Echo Pyramid (ESP32-S3, C++) | [devices/atoms3r](devices/atoms3r/) | [Setup](devices/atoms3r/README.md#setup) |
| Amazon Echo Gen 1 (rooted, own Linux, Go) | [devices/echo](devices/echo/) | [Unlock and setup](devices/echo/hardware/gen1/README.md) |
| Amazon Echo Dot 2nd gen (rooted, own Linux, Go) | [devices/echo](devices/echo/) | [Unlock and setup](devices/echo/hardware/dot2/README.md) |
| Fire TV stick: the assistant's screen and an assistant of its own (Android app, Java + core) | [devices/android](devices/android/) | [Install](devices/android/README.md#install) |
| Android phone: an assistant of its own with the TV's HUD (Android app, Java + core; first version) | [devices/android](devices/android/) | [Install](devices/android/README.md#the-phone-app) |
| Browser: written conversations and talking, from everywhere (a page + core on a server; first version) | [devices/web](devices/web/) | [Running it](devices/web/README.md#on-a-server) |

| Shared part | Folder |
|---|---|
| The assistant's Go program, running on the Echos, the Fire TV, the phone and the browser's server | [core](core/) |
| Persona and prompts, one source for every device | [shared/prompts](shared/prompts/) |
| Servers next to the devices (MCP servers, agent and its skill, WhatsApp relay, deployer, home gateway) | [services](services/) |
| Wake word training, Google and Spotify login, cost report | [tools](tools/) |
| The household's own values for every device (git-ignored; templates and how-to) | [local](local/) |

## Your own assistant

The assistant is what the household makes of it:

- **Name:** `ASSISTANT_NAME` in the household's secrets (`local/secrets.h`, which
  `core/tools/make_secrets.py` turns into `local/secrets.json` for the Echos, the Fire TV and the
  phone); default "Jarvis".
  The Home Assistant events and entities carry the name's lower-case slug (`<slug>_announce`,
  `<slug>_task`, `<slug>_conversation`, `binary_sensor.<slug>_presence`); the MQTT topics are
  `jarvis/...`. Paths, the binary (`jarvis ctl`), the apps (`dev.jarvis.*`) and the secrets
  switches (`JARVIS_*`) keep the name "jarvis" whatever the assistant is called.
- **Persona:** `shared/prompts/persona.h` is Jarvis, the default: a composed, politely formal
  British butler with a bone-dry wit, after the films. Another character goes into
  `local/persona_local.h` (git-ignored, the same constants), used by the M5 build instead. For the Echo,
  `py -3 core/tools/extract_prompts.py --persona` writes `local/persona.json`,
  which goes to the Echo's state directory as `persona.json`.
- **Wake word:** the built-in model is "Hey Jarvis" (microWakeWord by Kevin Ahrendt / esphome). An
  own model is set with `wake_model` in the device settings and trained with
  [tools/wakeword](tools/wakeword/).
- **Language:** German today; the prompts are in [shared/prompts](shared/prompts/).

## Features

Everything below works on the Echos and the M5 unless it is marked *(Echo)* or *(M5)*. The Echo is
the household's main device; the M5 is a second speaker. Details: [devices/echo/docs/16-assistant.md](devices/echo/docs/16-assistant.md)
and [devices/atoms3r/docs/architecture.md](devices/atoms3r/docs/architecture.md).

### Conversation
- Wake word on the device ("Hey Jarvis" built in, microWakeWord; or an own model trained on the household's voices,
  [tools/wakeword](tools/wakeword/)) or the action button. After the wake word the light shows at
  once, no cue plays; the user goes on talking right after the wake word. The device takes the first
  words itself and decides before GPT Live gets any audio: no words (an empty transcription
  too), or words not meant for
  the assistant (the TV, people in the room; asked of the Decisions API), end silently; a long stretch
  of voice without words (3 s or more) or voice under music gets one "Wie bitte, Sir?" (the M5: a tone); after 15 s without words
  the device stops listening, also while the TV or people talk on; a quick command
  runs without GPT Live; only the rest goes to GPT Live, with the recording. GPT Live connects
  ahead meanwhile, without audio. A promise to look something up that nothing followed is
  reminded, and the conversation waits for it instead of ending after 10 s.
- Full-duplex speech with GPT Live, interruptible *(Echo: the DSP's echo cancellation, for Gemini
  Live Duplex our own, which remembers the room over a restart; Echo Dot 2: our own; both `echo_cancel`, off by default; the M5 mutes
  its microphone while it speaks)*; a backend model with the tools behind it.
- Persona with adjustable cheekiness per person, child-friendly for children; name (`ASSISTANT_NAME`), voice and
  language from [shared/prompts](shared/prompts/).
- Quick commands without GPT Live: the house (every light, plug, blind, fan, heating or scene in
  Home Assistant: "Licht in der Küche aus", through HA's own sentences), the time and the date
  ("Wie spät ist es?"), music ("Pause", "lauter", "nächstes Lied", an artist, the favourites, move
  it to another speaker) *(Echo)*, video pause/play *(Echo)*, the mobile phone's call ("geh ran")
  *(Echo)*, timers and alarms *(Echo)*. Rules first, every other first utterance goes to the
  Decisions API (gpt-6-luna, 0.3-0.6 s).
- Thinking harder (`think_harder`), background tasks that report back later, research split into
  parallel runs *(Echo)*; reading web pages and whole websites (Tavily).
- One monthly budget for web searches over all devices, by what Tavily bills beyond the free plan; once
  it is spent the assistant asks before it searches on *(Echo)*.
- Notices into a running conversation: reminders, results, an urgent mail, an appointment coming
  close.

### Memory and learning
- A profile per person, facts, topics with dossiers, every conversation with its transcript
  (Google Drive archive); `recall` searches it ("Wo waren wir bei der Radtour?").
- The Drive folder is an Obsidian vault: dossiers, conversations, dreams and the rulebook are
  Markdown with properties and wikilinks (person, topics, the conversation an entry came from), so
  the graph shows who talked about what; older text notes are converted on the main Echo, and
  `recall` also finds the household's own notes in the folder.
- The archive stays an overview: short commands get no note of their own, and conversations older
  than a month are folded into one note per week (summaries, people, topics), their transcripts go
  to the Drive trash *(folding: Echo)*. The nightly dream condenses the facts towards about 50.
- The memory's links as knowledge: `related` answers what belongs to a person or a topic (their
  topics, people, conversations, rules, facts) from the device, and every person of the household
  gets a page in the vault with profile, topics and rules, with room for the household's own notes
  *(Echo)*.
- Consolidation after every conversation (lasting facts also when the speaker is unknown or the
  conversation also had a topic); a nightly dream on the main device that tidies the memory, merges
  doubles, closes stale topics and finds patterns across days (only with evidence from several
  days), and keeps what a rule needs (what was already told, not to repeat it).
- Behaviour rules from corrections ("Nenn mich nicht Sir"), sorted into a rulebook; rules the assistant
  learns itself from how people react stay tentative until confirmed.
- Learning from behaviour *(Echo)*: quick commands, music, lights, timers, arrivals and departures
  go into a behaviour log; the dream turns routines into habits ("Gewohnheit: …").
- Weekly learning report *(Echo)*: what the assistant learned on its own, numbered, by Telegram or
  WhatsApp; answering "2 stimmt nicht" corrects it.
- Skills the user teaches ("Wenn ich Guten Morgen sage, dann …").
- Preferences read from the rules (briefing hour, mail digest, urgency) instead of fixed settings.

### Initiative and the day *(Echo)*
- Agenda of calendar, to-dos, deadlines from mails and open matters (affairs) kept consistent: a
  cancelled trip takes its bookings with it; done or obsolete matters never come up again.
- Morning briefing in the first conversation of the day; tomorrow's appointments in the evening.
- Initiative: the assistant looks for ways to help on its own (leaving times with traffic, overlapping
  appointments, follow-ups on matters waiting for an answer, parcels, open windows, and what Home
  Assistant automations report with `<slug>_suggestion`, e.g. the depot watch), weighs each
  case and tells it at the right moment, or plans it for later; it learns from accepted and
  declined suggestions. "Heute nicht" pauses the hints.
- The assistant's own to-do list in Google Tasks for matters from mails and conversations.
- Mails settle matters: a receipt or confirmation ("the return is on its way back", "paid") closes
  the matching affair, also one from the user's own to-dos or the calendar of the next two weeks;
  the message about the mail says so and ticks off the to-do (or offers to, by the user's
  `affair_trust`) and offers to delete the appointment.

### Smart home
- Home Assistant over MCP: lights, devices, scenes, climate, covers, shopping list; creates HA
  automations ("jeden Abend um zehn …") and lists, shows, changes, switches off and on and deletes
  them, also those made in HA's own UI (`home_automations`, after a confirmation). It
  can look into HA itself (logs, history, automations' traces) but not change its configuration
  *(Echo)*.
- Many tools: those of large MCP servers are loaded by a tool search only when needed *(Echo)*.
- All tools of Home Assistant's administration and of connected MCP servers, for the admin; what changes
  something there waits for a spoken or written yes (in the browser: a click) *(Echo)*.
- HA can make the assistant speak, act or start a conversation (`<slug>_announce`, `<slug>_task`,
  `<slug>_conversation`, the slug being the lower-case name, "jarvis" by default), or give it a
  hint for its initiative (`<slug>_suggestion` *(Echo)*); presence ("Wer ist zu Hause?", "Wo ist Alex?").
- n8n flows give the assistant a task and go on with its answer, make it speak or start a
  conversation, and start on any Home Assistant event or state, with two nodes of our own
  ([services/n8n-nodes](services/n8n-nodes/README.md)) *(Echo)*.
- Each speaker is a Home Assistant device over MQTT discovery: state, volume, a stop and a talk
  button, announcements in its room (`notify.send_message`), events for automations (wake word
  with its score, a silent false start `wake_word_silent`, button, conversation; timer *(Echo)*) and diagnostics (memory, WiFi, version, last error); the
  M5 also its microphone switch and presence. The rest of this item is *(Echo)*:
  The speaker's name and room are set in HA's UI; it takes them over everywhere (peer link,
  Spotify Connect, Bluetooth, the SIP caller name). From HA also: timers and alarms, the wake word's
  sensitivity, whether it may become primary, a night mode with its own volume and
  a dimmed ring (when is night: an HA automation the assistant reschedules on request), the ring's
  brightness as a setting, also by voice when the ring is named (never off and no lamp of the
  room: it is the wake word's feedback, so "Licht aus" or "Licht dimmen" leave it alone). An assistant device per household: hints paused per person, each person's last room.
- Reminders ordered aloud at a speaker are said at that speaker; HA's `<slug>_announce` and
  `<slug>_conversation` events take a room *(Echo)*.
- Room presence sensor on the M5 (`room_sensor`, `binary_sensor.<slug>_presence`) *(M5)*.
- Alexa Echos at home through HA: radio, Spotify's own mixes, speaking and announcing.

### Timers *(Echo)*
- "Timer zehn Minuten für die Nudeln", "Weck mich um halb sieben", "Timer aus": set on the device,
  confirmed by a short sentence; ringing in its room until the action button or the wake word.

### Phone
- SIP phone in the LAN (e.g. FritzBox): answers calls with memory and tools, recognises callers,
  calls household members, calls businesses for you and reports back; presses keys in voice menus.
- Follow-ups for calls made on your behalf: retries, call backs that continue the task, a history
  per number *(Echo)*.
- The speaker in calls: listening in to the room from outside, intercom both ways - with the room of
  any of the assistant's speakers ("verbinde mich mit dem Arbeitszimmer") -, a running call on the
  speaker, the assistant joining a call as a third party, dialling someone for you *(Echo; the M5
  can listen in)*. The way into the room adapts to a noisy line, so the room stays audible to the
  caller; every call logs how the microphone went.
- A call the assistant makes for you: listen in or talk along from the pick-up, or step in later;
  a call running at any Echo, outgoing or incoming, comes onto the speaker where you are *(Echo)*.
- From the phone app: calls you make yourself go from the phone, calls with a task for the
  assistant over the landline at home with the result as a message; listening in and talking along
  on the phone, from the pick-up or to any call running at home, also away from home *(phone app)*.
- The mobile phone over Bluetooth: hands-free unit, calls ringing at the Echo with the caller's
  name, calling by voice, the assistant as third party in a call, pairing by voice *(Echo Gen 1)*.
- Guests: numbers not released get a polite guest mode; the message reaches the admin.

### Messages and mail
- Telegram: chat, voice notes, photos and documents with the same tools and memory; commands
  `/neu`, `/aufgaben`, `/skills`, `/freigabe`. A photo sent there or over WhatsApp can be asked about in
  any conversation for a day, also on the phone (`look_at_picture`) *(Echo)*. The chat knows the hints,
  reminders and results the assistant sent there unasked, and the message one answers in Telegram,
  so a plain "yes" is enough *(Echo)*.
- WhatsApp on the household's own number: chat, voice notes, photos, documents; images, files and
  reports for people without Telegram *(Echo)*; outside WhatsApp's 24-hour window a template, the
  rest when the person answers *(Echo)*.
- Relaying messages between household members with the sender.
- The assistant's own mailbox: mail commands, sending mail, attachments, e-mail printing.
- Watching the household's private mailboxes (IMAP or Gmail): sorting, notices for what matters,
  an evening digest, search, parcels from shipping mails, tidying released categories into the
  trash or archive; the same mail in two of a person's mailboxes is told once *(Echo)*.
- Parcel tracking: the tracking numbers from shipping mails (any carrier, every watched mailbox)
  followed with 17TRACK through Home Assistant; every status change is told to its person, as the
  person's rules allow *(Echo)*.

### Google and the world
- All calendars (create, change, delete, free slots), contacts (read and write), birthdays, Tasks,
  Sheets tables, Drive files.
- One Google login for every device: the main Echo renews it by a link to the admin, the other
  Echos, the sticks and a member M5 take it from there (the M5 when its own is refused).
- Google's hosted Workspace MCP servers *(Echo, Fire TV, phone)*: with a second, agentic OAuth
  client, calendar, to-dos, Sheets values and Gmail sorting go through Google's MCP servers
  (required for AI agents from 2027-02-01); birthdays, saving contacts, deletes and the Drive
  folder stay on the first client, and so, until then, do the contact search (Google's gives
  names only), Gmail search and reading and every action Google's MCP servers only do after an
  approval in the browser (creating and changing events, for one); without the agent login
  everything stays on REST until then.
  Google's MCP servers can also be connected as MCP
  servers of their own, with the same login.
- Maps: places with opening hours and phone numbers, travel times by car, transit and bike;
  weather, warnings, pollen, air quality; monthly request limits.
- Web search; Gemini for video summaries.
- Depot watch (Trade Republic, read only): the holdings, valued with public quotes every 15
  minutes, change today, gain, cash and allocation (`portfolio_overview`, `portfolio_positions`,
  `portfolio_history`, for the admin only); the Raspberry Pi fetches them from Trade Republic,
  the server values them and never holds the session ([services/portfolio](services/portfolio/)).
  A lost Trade Republic session is reported by Telegram, and the login runs through the assistant:
  it asks for the code from the app (`portfolio_login_start`, `portfolio_login_code`). Big moves
  of a position or the whole depot, a single stock or coin weighing too much and heavy losses go
  to the assistant's initiative as hints *(Echo)*.
- Depot analysis: risk, past crises replayed, comparison with world stocks, DAX, gold, silver, bonds and
  interest rates (`portfolio_analysis`); how the depot could develop, as a range, with a savings plan
  (`portfolio_projection`); relevant news, central banks, Donald Trump's posts and reports on Elon Musk's
  (`portfolio_news`). Forecasts are checked afterwards. Strong moves after a post go to the initiative
  *(Echo)*. An analyst agent (`portfolio_assessment`) is prepared, not in use yet. No buy or sell advice.

### Music and TV
- Spotify on any Spotify Connect speaker, each Echo one itself *(Echo)*: music, podcasts,
  audiobooks, moving between speakers, playlists, liked songs, history, mixes the assistant puts together;
  per person with their own account; music gets quiet while the assistant listens or talks. On a
  phone it checks that the music really starts, and says why not (the phone's battery saver).
- A Bluetooth speaker nearby as the assistant's voice, its own volume raised through Home
  Assistant when it is nearly zero *(Echo Dot 2)*.
- YouTube on any TV in the LAN (DIAL and the Lounge API), pause and seek, summaries.
- Fire TV: films and series by title, apps, on/off, remote keys.
- The TV as the assistant's screen *(Echo, Fire TV)*: "zeig mir …" shows it on the TV in the room (or a
  named room, or every TV that is on): cards with facts, lists, recipe steps, timers, weather, the
  day, charts, tables, pictures and picture galleries (from the web search), choices to answer by
  number; web pages in a frame; videos with sound. Whatever goes to a screen (a TV or the phone)
  is shown graphically and in detail. A library of templates tells the assistant how each
  kind of answer looks best (the weather of
  the next days as a forecast with a chart, appointments as a timeline, recipes, comparisons,
  values, routes, parcels). The TV chooses between the corner above a running film and the whole
  screen and pauses the film for a long card; a full-screen card stays until closed or the next
  one; a sleeping TV is woken and the assistant waits until it is ready (`show_on_screen`, the app in
  [devices/android](devices/android/), [design and use cases](devices/android/docs/design.md)).
- The assistant visible on the TV *(Echo, Fire TV)*: a 3D hologram in the Echo ring's colours (amber at
  rest, turquoise listening, purple thinking, turquoise pulsing with its voice when speaking), with
  live captions of the conversation in the room (the assistant's newest words, about three lines, so a long
  answer does not cover the card); the console on the Fire TV's home screen.
- What the TV shows is context *(Echo, Fire TV)*: the card on the TV in a room and the end of the
  room's last conversation go into the next conversation there, on any of the assistant's devices (begun at
  the speaker, continued with the remote): "was steht da beim Donnerstag?" needs no new search.
- An assistant of its own on a Fire TV stick *(Fire TV)*: the same program as on the Echos runs in the
  app; hold the remote's microphone key and talk, it answers from the TV (Realtime API,
  `gpt-realtime-2.1-mini`, other voice models selectable in Home Assistant) and shows every answer
  with content on the screen; joins the Echos (peer link, Home Assistant device) or works without
  them; Fire TV's Alexa can be switched off. The stick keeps itself working after a restart
  (Alexa's voice app off again, the microphone granted, over Home Assistant's ADB), and the
  primary device starts the app on a stick where it does not run. Set up again after a factory
  reset, it takes the place of its former Home Assistant device and gets the releases again.
- An assistant of its own on an Android phone *(Phone, first version, #75)*: the same program in the
  app, never the household's primary; the Fire TV's HUD and 3D hologram upright, the hologram on
  top, the conversation and the assistant's cards below it; its button at the bottom: tap it to talk
  (it hears when you are done, tap again to end), or hold it while you speak (push to talk as on
  the Fire TV); while the app is open in front it also hears the wake word. The microphone is open only
  then. On the phone's loudspeaker it sounds as media and an echo canceller of our own (SpeexDSP)
  takes its voice off the microphone, so you can interrupt it by voice; on earbuds or in the car
  the call path. A Home Assistant device like the speakers; the landline stays with the speakers.
  The assistant operates the phone: navigation (on the car's screen in the car), calls and SMS by
  contact name, the messengers' waiting messages read out and answered (WhatsApp, Signal …), its
  music, apps, alarms and timers; calls and messages after a confirmation. Music on the phone
  pauses while it talks and plays on after. Notifications from the assistant on the phone and the car's
  screen ("schick mir das aufs Handy", a tap opens the card); a long research runs in the
  background and its result comes as a message. The hologram plays along under the
  fingers: a violet plasma filament to each finger as in a plasma ball, it charges until it explodes, it turns with a swipe, a double tap sends
  a shockwave.
  In the car: the HUD live on the Android Auto screen, the hologram moving in its state's colour
  with the turn's words or the card it showed in full size, beside a small panel with Sprechen /
  Unterbrechen / Beenden (older cars: rows with a picture of the card; so far in the Desktop Head
  Unit only, a real car takes the app only from Google Play, #5); no wake word in the car (the
  phone listens for it only while the app is open in front: false hits paused the music), a tap
  on Sprechen starts a conversation, a short tone says the car's microphone listens. A flight recorder keeps the app's log of
  each drive for debugging at home.
  On the watch (Wear OS, a companion of the phone app): a tile with the assistant's animated
  avatar and a complication for the watch face; a tap starts a conversation at once, a tap again
  ends it, with a tick each time. The watch is the phone's remote: the conversation is heard in
  the car while Android Auto is connected, else on Bluetooth earbuds or a headset, else on the
  phone itself; the watch shows where, the state and the answer.
  Away from home on mobile data too, without a VPN: the house's services over the home gateway
  (the Pi) and the VPS, with a client certificate per phone ([services/home-gateway](services/home-gateway/README.md)).
- The assistant in the browser *(Browser, first version)*: several written conversations with titles and
  history, the same on every computer and phone; the answer appears as it is written, with
  the tool at work, and can be stopped; tables, lists and code; pictures and files by button, paste or
  drop. Talking with the HUD and hologram as in the phone app (tap or hold). Sign-in with a
  passkey; a new device needs a code sent to the owner. Doors, the alarm, calls, messages to others and
  changes to the household's setup wait for a click that shows what will happen. What was written goes to the shared memory
  ([devices/web](devices/web/README.md)).
- Voice profiles *(Echo, Browser)*: GPT Live, Google's Gemini Live 1 or Gemini Live Duplex 1 (it listens while it
  talks, puts in a "mhm" and interrupts), each with its backend, several voices (samples on the browser's page) and a pace
  (how soon it answers or chimes in); chosen there or in Home Assistant, for phone calls on their own, from the next conversation on.
  The assistant knows its voice and changes it when asked ("wechsle zu GPT Live", "sprich wie der Butler"), also in the
  middle of a conversation or a call, which goes on with the new one; from any device for another room, the phone or
  everywhere ("sprich überall wie der Butler"), and Home Assistant shows the change.
  When Google cannot be reached, GPT Live answers.
- The Echo's ring as a music display *(Echo)*.

### Household and rights
- Several people with their own profiles, rules, accounts and rights; released by voice from the
  Google contacts, with a welcome mail (Telegram link, WhatsApp link, phone).
- Children are talked to child-friendly and may not call strangers; other people never reach the
  admin's private accounts.

### Several devices *(Echo; the M5 as a member in part)*
- Several Echos as one assistant: one answers the wake word (the louder one), shared memory, tasks
  and people on the primary; every Echo rings for the landline and can take the call.
- The primary role moves to another Echo when one fails. The primary tells the admin when an always-on device (Echo, M5) is silent for 10 minutes; phone and Fire TV sticks are not reported.
- Intercom between Echos; a room per Echo for announcements and conversations.
- Intercom from the phone app to any speaker at home, away from home too: over the home tunnel to
  an Echo, which takes it or passes it on to the Echo of that room *(phone app)*.

### More
- Images (`gpt-image-2`) printed, mailed or sent to the chat, right away also during a conversation
  *(Echo, Fire TV; the M5 after it)*, in portrait or landscape (printed sideways on A4); documents
  and CSV/HTML files.
- The server's network repairs itself when its network service gave up ([services/server-watch](services/server-watch/)).
- Further MCP servers connected by voice or chat: their tools become the assistant's tools.
- The server agent (services/agent-mcp; OpenHands with Claude Code or Codex): long tasks on a Linux server,
  reports by Telegram, announced only on a speaker the owner names, a call back on request; with
  `/freigabe an` changes wait for the owner's tap in Telegram. Its Google tools (services/mcp-servers)
  read the calendars through Google's hosted Workspace MCP servers once the agentic login is there.
- The assistant improves itself with a safety net *(Echo)*: the server agent builds a fix or feature on a branch
  and opens a pull request, the CI tests it; the owner merges it and makes a release.
- Releases: every version is a GitHub release of this repository (`v1.2.0`; pre-releases
  `v1.3.0-dev.4` for the development devices, the channel `dev`), with release notes from the
  merged pull requests and the Echo bundle and Fire TV APK, checked for secrets. Manifest and
  index are signed (ECDSA P-256); the Raspberry Pi keeps the releases in its store (served over
  HTTP to the home network), installs a release on every Echo and Fire TV stick of its channel,
  checks that the new version runs, rolls back when not, gives an Echo or stick that was
  switched off the release as soon as it is back, and reports it all in Telegram
  (`services/deployer`; the release workflow lives in the owner's private repository, so
  nothing in this public one can reach the home network). Every device reports its version and
  commit (`ctl status`, Home Assistant). At night a development release is made by itself when
  `main` has something new and is green; Dependabot's updates are merged once their checks pass.
  The server agent reads every Echo's status, logs and errors for the analysis, only reading and through the
  Pi (`ssh jarvis-diag`, skill `jarvis`) *(Echo)*. The Fire TV app is built and installed on every
  stick the same way, as an update that keeps its setup.
- Delivery: what the assistant brings unasked (results, reminders, hints) goes to the phone (Telegram or
  WhatsApp) at any time, really important matters as a phone call; a speaker or a TV only when the
  user names it, because nobody knows which room they are in.
- Backups of the memory in Google Drive, an error log, a self-test; tests on the devices (`jarvis
  ctl`, the M5's serial suite) and an evaluation bench for prompts and tools *(Echo)*.
- A stuttering voice is diagnosed in the log: when GPT Live's audio stops in the middle of speech,
  a `[Stall]` line says for how long, the Wi-Fi signal and the TCP retransmissions meanwhile
  (network or server), and the conversation's end counts them; the Echo's health log keeps the
  Wi-Fi signal every minute *(Echo, Fire TV, phone)*.

## Contributing

Ideas and bug reports are welcome as issues; security problems please privately (see
[SECURITY.md](SECURITY.md)). To change something, fork the repository and open a pull request to
`main`. It is merged when the checks pass and a code owner ([CODEOWNERS](.github/CODEOWNERS))
approved it. The checks ([ci.yml](.github/workflows/ci.yml)) run only for the parts a pull request
changes: Go (gofmt, vet, staticcheck, tests with the race detector, govulncheck, the ARM builds),
the M5 firmware (build, cppcheck), the Android apps (lint, builds), Python (ruff, the services'
tests), shell scripts (shellcheck), the workflows (actionlint) and a scan for secrets. Workflows
from a fork's pull request run once the owner approved them. Please keep household data (names,
addresses, devices) out of everything you send: your own values belong in the git-ignored files
described above.

## Thank you

The Echos in this project only run our own software because other people opened them first and
shared what they found. Without their work we would not have got anywhere. Our heartfelt thanks:

- **André Zwing** for [EchoRoot](https://gitlab.com/AndreRH/echoroot) and
  [u-boot-echo](https://gitlab.com/AndreRH/u-boot-echo): the
  [wiring](https://andrerh.gitlab.io/echoroot/CIRCUIT.html) that tells you what to solder to the
  Echo Gen 1, the [setup](https://andrerh.gitlab.io/echoroot/SETUP.html) and the base image. Its
  SD card gave us the open bootloader for our first root shell; its image gave us the SSH server
  and the start scripts that taught us how the Echo's audio, WiFi and LEDs come up. Everything we
  built on the Echo Gen 1 stands on this foundation.
- **Kent Sørensen** for finding the 3.3 V output on TP19 (credited on EchoRoot's wiring page).
- **MWR Labs** (now [Reversec](https://labs.reversec.com/advisories/2017/08/amazon-echo-rooting))
  for the 2017 research that showed the Echo's debug pads and its boot from an external SD card.
- **xyz** for [amonet](https://github.com/xyzz/amonet), the MediaTek bootrom exploit, **k4y0z**
  for its first port to the Echo Dot 2nd gen and **R0rt1z2** for
  [continuing and releasing it with TWRP](https://github.com/R0rt1z2/amonet/tree/mt8163-biscuit):
  the unlock of our Echo Dot is entirely their work.
- **bboe** for [firebreak](https://github.com/bboe/firebreak), **wilbowes** for the
  [EchoMuse rooting notes](https://github.com/wilbowes/EchoMuse/blob/main/docs/rooting.md) and
  **HuskerMinion** for [TECHO5](https://github.com/HuskerMinion/techo5), which guided us
  through the Dot's unlock and its own Linux.

Other third-party parts (wake word model, TensorFlow Lite Micro, certificates): see
[NOTICE](NOTICE).

## License

[PolyForm Noncommercial License 1.0.0](LICENSE): free for noncommercial use; commercial use needs a
separate license from the author. Third-party parts are under their own licenses (see [NOTICE](NOTICE)).
