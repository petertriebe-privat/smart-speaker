# Google's hosted Workspace MCP servers (core/)

Google announced on 2026-11-24 that from **2027-02-01** "AI agents or similar access tools must use
Workspace MCP servers or the Workspace CLI to access Workspace data, rather than calling Workspace
REST APIs directly", and recommends keeping "traditional non-agent features" on a separate OAuth
client. The owner decided (issue #34): move the assistant completely to Google's hosted MCP
servers; what they lack stays on REST through a second, non-agentic client.

Code: `core/internal/google/workspace.go` (login, endpoints, `Workspace.Call`),
`calendar_mcp.go`, `todos_mcp.go`, `sheets_mcp.go`, `contacts_mcp.go`,
`core/internal/mailwatch/gmail_mcp.go`, `core/internal/mcp/client.go` (`TokenSource`,
`CallToolResult`), `core/internal/mcpservers` (`"auth": "google"`). Tests with a fake MCP server
and token endpoint: `google/workspace_test.go`, `mailwatch/gmail_mcp_test.go`,
`mcpservers/google_auth_test.go`. Status 2026-11-29: built and unit-tested only. **First login
2026-12-03** (agentic Desktop client, `ctl tool` on an Echo): `list_events` (all calendars),
the whole to-do cycle (`add_todo`, `list_todos`, complete, reopen, delete) work over MCP; events
created, changed and deleted (timed and all day) and the Gmail search work over REST (below).
People `search_contacts` takes `query` and `maxResults` and gives names only (`results[].name`),
no numbers or addresses: `find_contact` stays on REST while that is allowed.
**Approvals:** Google's servers refuse some tools on v1self with JSON-RPC `-32021`
("This action requires user confirmation, which this client does not support",
`requiredCapabilities: elicitation.form`), contrary to the docs that v1self leaves those tools
out: Calendar `create_event` and `update_event`, Gmail `get_message` and `get_thread`; Gmail `search_threads`
answers with no threads and `omittedContent` `DATA_PROTECTION_POLICY` (only the view
`THREAD_VIEW_IDS_ONLY` gives the ids). A spoken conversation cannot give that approval, so
(`google.ErrNeedsApproval`, `RESTInstead`): a tool answered `-32021` did nothing, the feature goes
over REST while that is allowed and the tool is not asked again until the restart (create and
update events, Sheets values, Gmail); Gmail search and reading stay on REST from the start
(`mailwatch.gmailReadOverMCP`). After 2027-02-01 these features answer that Google wants an
approval: support for form elicitation (an approval sent to the admin) is a separate piece of
work. Everything still marked *unverified* below is open.

## Two logins

| | REST client (as before) | Agentic client (new) |
|---|---|---|
| Secrets | `GOOGLE_CLIENT_ID/_SECRET/_REFRESH_TOKEN`, `GOOGLE_WEB_CLIENT_ID/_SECRET` | `GOOGLE_AGENT_CLIENT_ID/_SECRET/_REFRESH_TOKEN`, `GOOGLE_AGENT_WEB_CLIENT_ID/_SECRET` |
| Client | Desktop + Web application | the same two types, both created with **"Use this client for an AI-powered agent"** (else Google answers `invalid token`) |
| Login | `tools/google_auth.py`, or the link to the admin | `tools/google_auth.py --mcp`, or the link to the admin (redirect `<WHATSAPP_RELAY_URL>/google` as for the first web client; the `state` tells the two links apart) |
| Stored | `state_dir/google.json`, `google_login.json` | `state_dir/google_agent.json`, `google_agent_login.json` (secondaries take it from the primary's mirror like `google.json`; the member M5's `/google_login` serves only `google.json`) |
| Scopes | calendar.events, calendar.readonly, contacts, drive, tasks, gmail.modify | calendar.calendarlist.readonly, calendar.events, tasks, spreadsheets, gmail.modify, contacts.readonly |

The access token (1 h) is refreshed 5 min before it expires and shared by all products and by
MCP servers in `mcp.json` with `"auth": "google"`; a 401 fetches a new one once. A refused refresh
token sets the agent login's `LoginNeeded`: the link goes to the admin (again every
`GOOGLE_LOGIN_REMIND_MS`), and the tools answer that the agent login has expired. `google_login`
sends both links when both clients have a web client. With an agentic web client but no agent
login yet, the first link goes out at the start.

**Fallback:** without an agent login every feature stays on REST until `GOOGLE_REST_UNTIL`
(default `2027-02-01`, `prompts.TextOr`; before the clock is set REST is allowed). After that
date the MCP-mapped features answer "Google now needs the assistant's agent login" instead of
calling REST; the REST exceptions below keep working. An MCP call that fails is not retried over
REST (a write could happen twice), except the contact search while REST is allowed (its schema is
unverified).

## Setting up the Cloud project (once)

Learned at the first login (2026-12-03):

- **Publishing status "In production"**: in "Testing" refresh tokens expire after 7 days.
  Production needs the Branding page complete (app name, support e-mail, home page and privacy
  policy URL on a domain listed under authorized domains). Do **not** submit for verification: an
  unverified app works for up to 100 users, with a warning at the consent.
- **Every MCP API enabled** in the project, each on its own (API Library):
  `calendarmcp.googleapis.com`, `tasksmcp.googleapis.com`, `gmailmcp.googleapis.com`,
  `sheetsmcp.googleapis.com`, `drivemcp.googleapis.com`, plus `people.googleapis.com`. Without
  it `initialize` and `tools/list` still work, but `tools/list` comes with **HTTP 403** and every
  `tools/call` answers HTTP 403 with an `isError` result "<Product> MCP API has not been used in
  project … or it is disabled" (`mcp.Client` reports it as `HTTP 403 …`).
- The agentic Desktop client (checkbox "Use this client for an AI-powered agent"), then
  `py -3 tools/google_auth.py --mcp local/<client>.json`.

## Endpoints

`https://<product>mcp.googleapis.com/mcp/v1self` for calendar, tasks, sheets, gmail, drive:
v1self is the endpoint "for MCP hosts that don't support form elicitation"; it leaves out the
tools that need an approval in the browser (Calendar `delete_event`, Tasks `delete_task`, Drive
`upload_file_revision`, Gmail `send_message`/`reply`/`forward`). People has no v1self and does
not use elicitation: `https://people.googleapis.com/mcp/v1`. One MCP session per product, made at
the first call (lenient `initialize`: the 2026-07 protocol has no sessions), one request at a time
per product, `GOOGLE_MCP_TIMEOUT_MS` (60 s), replies capped at `MCP_REPLY_BYTES` (512 KiB). Tool
results are read from `structuredContent`, else from the text as JSON.

## Mapping

The assistant's tools keep their names, parameters and texts (prompts and the M5 golden file are
unchanged); only the backend changes.

| Assistant | MCP tool | Notes |
|---|---|---|
| `list_events`, agenda (`Events`), affairs | calendar `list_calendars`, `list_events` per calendar | REST event shape (verified on the tool page); `startTime`/`endTime` local without offset, `timeZone` = `CALENDAR_TIMEZONE`; answers' `dateTime` turned into local time; `fullText` for the query; `eventType` includes `BIRTHDAY` |
| `create_event` | calendar `create_event`, **REST** while Google wants an approval for it (2026-12-03: it does) | all day: `allDay` with `startTime` = first day 00:00, `endTime` = day after the last 00:00 (*unverified* whether the end is exclusive) |
| `update_event` | calendar `get_event`, `update_event`; **REST** for both once `update_event` wants an approval | only the changed fields; times with `allDay` |
| `delete_event` | **REST** | `delete_event` is v1 only; the event id from MCP is assumed to be the REST id (*unverified*) |
| `find_free_time` | calendar `list_events` (250 per calendar) | not `suggest_time`: its semantics (attendees, preferences) differ from "busy events of my own calendars" |
| `list_todos`, `add_todo`, `change_todo` (complete, reopen, edit) | tasks `list_task_lists`, `list_tasks`, `create_task`, `complete_task`, `uncomplete_task`, `update_task` | the date is `scheduledDate` (`deadlineDate` read when there is none); `update_task` with `scheduledDate: ""` removes it |
| `change_todo` delete | **REST** | `delete_task` is v1 only; the MCP ids are not the REST ids: the REST task with the same title in the list with the same title is deleted if there is exactly one |
| agenda `DueTodos`, affairs `AllOpenTodos`, `AddOwnTodo`, `CompleteTodo`, `OpenTodos` | tasks `list_tasks` (all lists in one call, `timeFilter` SCHEDULED_TIME), `create_task`, `complete_task` | |
| a missing task list (add_todo, the assistant's own list) | **REST** | no MCP tool makes a list; found again by title over MCP |
| `read_sheet`, `add_sheet_row`, `update_sheet_row` | sheets `get_values`, `append_values`, `update_values` | no `valueInputOption`: whether input is parsed as USER_ENTERED is *unverified*; `updatedRange` of the append answer *unverified* (a flat one is read too) |
| finding a sheet, making one, `delete_sheet` | **REST** (Drive folder) | the folder `<assistant>/Tabellen` is the assistant's storage, see Drive below |
| `find_contact` | **REST** while allowed, then people `search_contacts` | `query`, `maxResults`; the answer has names only (`results[].name`, 2026-12-03), so REST while it is allowed |
| `search_private_mail`, `read_private_mail` (the admin's own Gmail) | **REST** (`gmailReadOverMCP` off: Google withholds mail content without an approval) | the mapping below is kept for when approvals work |
| sorting, labels, trash (the admin's own Gmail) | gmail `search_threads`, `get_message` (MINIMAL / PLAIN_TEXT), `list_labels`, `create_label`, `update_message_labels`, `trash_message`, `untrash_message` | mapped inside `gmailDo`: callers unchanged. Search returns the messages of the matching threads (at most 5 per thread, drafts left out). `get_message` has no headers but From/To/Subject/date: the "mailing list" and "automatic" hints are lost over MCP. `batchModify` becomes one call per message. `trash_message` on v1self *unverified* |
| MCP servers in `mcp.json` | any hosted Workspace MCP server | `connect_mcp_server` with a `https://*.googleapis.com` URL and no token sets `"auth": "google"`; the token is only ever sent to `*.googleapis.com` |

## What stays on REST (the non-agentic client), and why

- **Contacts:** `upcoming_birthdays` and the initiative's birthdays (`Birthdays`: all connections
  with birthdays; People MCP only searches), `save_contact`, `delete_contact` (console), the caller
  directory (`CallerName`: all connections with their numbers). People MCP is read-only.
- **Calendar:** `delete_event` (v1 only).
- **Tasks:** `delete_task` (v1 only), making a task list (no tool).
- **Drive, all of it:** backups (`core.json`, `people.json`, `tasks.json`), the memory's archive
  and vault (topics, conversations, week notes, `Regelbuch.md`, person pages), files
  (`send_file`, `list_files`, `read_attachment`'s copies), the sheets folder. They depend on
  `appProperties` (the folder mark, `source`, `topic`, `at`), which `create_file`/`search_files`
  cannot set or query, on replacing a file's content (`upload_file_revision`: v1 only) and on the
  `drive` scope for the household's own notes. These are deterministic storage, not agent access.
- **Gmail:** the new-mail watcher's `profile`/`history` (no MCP tool), attachments
  (`read_attachment`: no download tool on Google's server), and every other person's watched
  mailbox (`WATCHED_MAILBOXES` with their own refresh token from `--gmail-only`: each would need
  their own consent to an agentic client; follow-up).
- Assistant-written mail goes through the assistant's own mailbox as before (no Gmail send).

## Parity gaps

- **Selected calendars:** `list_calendars` has no `selected`/`hidden`/`primary`/`accessRole`: all
  calendars of the list are read, hidden ones too; whether one is the user's own comes with its
  events (`accessRole` of `list_events`). The main calendar is read without `calendarId`; if it is
  listed again under its address its events are skipped as seen (key id + start).
- **Calendars under a DLP or grounding policy:** since 2026-12-06 (at the latest) Google refuses
  the whole `list_calendars` with the tool error "Cannot complete request because one or more
  calendars are restricted by DLP or grounding policies", while `list_events` of the main calendar
  (all event types) still answers. The refusal is not a login problem, so no login link went out,
  and the whole calendar (agenda, affairs, `list_events`) failed. Since then the list goes over
  REST while it is allowed (`GOOGLE_REST_UNTIL`), then the main calendar alone; the events stay
  on MCP, a calendar whose `list_events` is refused is skipped (logged). Which calendar of the list
  carries the policy is not known yet (a calendar shared from a Workspace with a DLP rule is
  likely).
- **Daily limit:** an MCP server takes 5000 `tools/call` requests per day, project and product
  (Standard Tier, from midnight Pacific Time = 09:00 in Germany; refused calls count, too). The
  calendar hit it every afternoon from 2026-12-10 (HTTP 429, "Daily Free Requests"): each of six
  devices read every calendar every 5 minutes, about 115 requests an hour per device (measured
  2026-12-15: 828 and 917 from 09:00 to 16:20 on two Echos), and four calendars under a policy
  were refused at every fetch. Since then only the primary fetches the agenda
  (`agenda.json` in its state, the others read it from the mirror, and fetch themselves only when
  it is older than their interval plus 10 minutes or after a change of their own); a calendar
  refused by a policy is left out for 6 hours; and once the limit is reached the server is not asked
  again before the reset: REST serves instead while it is allowed (`ErrDailyLimit`,
  `RESTInstead`), but not for the to-dos, whose ids differ. Expected: about 2000 calendar requests
  a day. Raising the limit needs the paid Scaled Tier.
- **IDs:** calendar ids are kept (`<calendar id>/<event id>`). To-do ids over MCP are
  `mcp:<list id>/<task id>`; ids from before the switch still go over REST while it is allowed, and
  the affairs' sync does not judge them (`TodoRefCurrent`), so the assistant's own to-dos made
  before the switch are not marked done by mistake.
- **Pagination:** calendar 50 per calendar (more: "narrow the period", as before), to-dos 5 pages
  of 100, mail search one page of at most 50 threads.
- **Declined events:** `attendees[].self/responseStatus` as before (verified on the tool page).
  **Free events:** `transparency` or `availability: AVAILABILITY_FREE`.
- **Time zones:** sent as local times with `timeZone`; answers converted to local time.

## The server agent (services/mcp-servers/google_server.py)

The server agent (OpenHands, through agent-mcp) takes MCP servers with a static `Authorization`
header; Google's servers need an OAuth access token that expires after an hour, so the agent
cannot be pointed at them directly. Also, `google_server.py` enforces a policy Google's servers do
not: Drive limited to one folder, no trash or spam in Gmail, no send. So `google_server.py` keeps
its tools and policy and calls Google's servers behind them (`google_mcp.py`, 17.12.2026; tests
with a fake token endpoint and MCP server in `test_google_mcp.py`):

- The agentic token from `GOOGLE_AGENT_CREDENTIALS` (`tools/google_auth.py --mcp`), refreshed 5
  min early, a 401 fetches a new one once; one session per product, as core's `Workspace`.
- `calendar_events` over MCP (`list_calendars`, `list_events` per calendar, local times and
  `CALENDAR_TIMEZONE`, the event types Google Calendar shows). A refused calendar list (the DLP
  refusal above) falls back to REST's list while allowed, then the main calendar alone; a calendar
  that is refused is named in the answer, the rest is shown.
- Gmail, Drive and the contact search stay on REST until `GOOGLE_REST_UNTIL` (2027-02-01) and
  refuse after it with a pointer to #51: Gmail reading wants the user's approval over MCP, Drive's
  folder policy needs `appProperties`, which the Drive MCP server cannot set or query, and People's
  `search_contacts` gives names only.
- Not yet switched on on the server: it needs the agentic login's JSON there (the server agent's
  account), then `GOOGLE_AGENT_CREDENTIALS` in its environment. Not tried against Google yet.

## The M5

Not ported (see the follow-up issue). The M5 keeps REST; its MCP client has static tokens only.
