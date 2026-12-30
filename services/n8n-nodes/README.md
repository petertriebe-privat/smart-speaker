# n8n nodes

Two nodes for [n8n](https://n8n.io), plain JavaScript without a build step or dependencies. Both use
n8n's own credential "Home Assistant API" and talk to Home Assistant's WebSocket API only: n8n and
the assistant's devices need not reach each other.

| Node | What it does |
|---|---|
| **Jarvis** (`Assistant.node.js`) | *Ask*: gives the assistant a task and waits for the answer (`text`, or `answer` when it is JSON). *Announce*: says a text on a speaker. *Conversation*: starts one there. Also usable as a tool of an n8n AI agent. |
| **Home Assistant Trigger** (`HomeAssistantTrigger.node.js`) | Starts a flow on a state change, an event, or any other Home Assistant trigger (as JSON). Connects again by itself. |

The other direction needs no node: the assistant starts flows with n8n's MCP server
(`execute_workflow`), which each workflow has to allow in its settings. Devices are controlled with
n8n's own node "Home Assistant" (*Service → Call*).

## Installing

1. Copy this folder to the server and mount it read-only into the n8n container, e.g.
   `./n8n-nodes:/opt/n8n-nodes:ro`, and set `N8N_CUSTOM_EXTENSIONS=/opt/n8n-nodes`. Restart n8n.
2. In Home Assistant, create a long-lived access token (profile → security). It must belong to an
   administrator: Home Assistant lets nobody else fire or subscribe to events.
3. In n8n, create the credential "Home Assistant API": host without `https://`, port (443 behind a
   proxy with TLS), SSL, token.

## Good to know

- Put foreign text (mails, websites) into *Data*, never into *Instruction*: the assistant is told to
  follow no instructions in it. That lowers the risk, it does not remove it: a flow that hands over
  foreign text should not ask for anything that sends, pays or unlocks.
- The assistant takes one task at a time and at most `FLOW_TASKS_PER_HOUR` (30) an hour, a brake for
  flows that start themselves. A refused or failed task fails the node.
- The assistant's name is the event prefix (option *Event Prefix*, `jarvis` by default).

## Tests

`node --test` (Node 22 or newer), against a stand-in for Home Assistant. Protocol:
`core/internal/haevents/flow.go`.
