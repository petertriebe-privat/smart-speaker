package google

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"echo-assistant/internal/mcp"
	"echo-assistant/internal/prompts"
)

// Google's hosted Workspace MCP servers. From 2027-02-01 Google requires AI agents to reach
// Workspace data through them (or the Workspace CLI), not through the REST APIs; the OAuth
// client has to be created with "Use this client for an AI-powered agent". So the account has two
// logins (devices/echo/docs/23-google-mcp.md):
//
//   - the agentic client (GOOGLE_AGENT_*): Calendar, Tasks, Sheets values, Gmail search, reading
//     and labels, contact search, all as MCP tools of <product>mcp.googleapis.com;
//   - the REST client (GOOGLE_CLIENT_* as before): what the MCP servers lack (birthdays, saving
//     contacts, the caller directory, deleting events and to-dos, making task lists, the Drive
//     folder with backups, archive and files, Gmail's history and attachments, other people's
//     mailboxes) and, until GOOGLE_REST_UNTIL (2027-02-01), everything while the agentic client
//     has no login yet.
//
// The endpoints are /mcp/v1self (no form elicitation: the tools that need an approval in the
// browser are left out there, e.g. delete_event, delete_task, upload_file_revision); People has
// no v1self and needs no elicitation, so /mcp/v1. One MCP session per product, made at the first
// call; one request at a time per product.

const (
	agentSavedFile   = "google_agent.json"
	agentPendingFile = "google_agent_login.json"
)

// AgentScopes: what the MCP tools the assistant calls need (the per-tool pages of
// developers.google.com/workspace/*/reference/mcp), as AGENT_MCP_SCOPES in tools/google_auth.py.
var AgentScopes = []string{
	"https://www.googleapis.com/auth/calendar.calendarlist.readonly", // list_calendars
	"https://www.googleapis.com/auth/calendar.events",                // list/get/create/update_event
	"https://www.googleapis.com/auth/tasks",                          // the Tasks tools
	"https://www.googleapis.com/auth/spreadsheets",                   // get/append/update_values
	"https://www.googleapis.com/auth/gmail.modify",                   // search, read, labels, trash; never sends
	"https://www.googleapis.com/auth/contacts.readonly",              // People search_contacts
}

// mcpEndpoints: the server of each product.
var mcpEndpoints = map[string]string{
	"calendar": "https://calendarmcp.googleapis.com/mcp/v1self",
	"tasks":    "https://tasksmcp.googleapis.com/mcp/v1self",
	"sheets":   "https://sheetsmcp.googleapis.com/mcp/v1self",
	"gmail":    "https://gmailmcp.googleapis.com/mcp/v1self",
	"drive":    "https://drivemcp.googleapis.com/mcp/v1self",
	"people":   "https://people.googleapis.com/mcp/v1",
}

// IsWorkspaceMCP: the URL is one of Google's hosted MCP servers (*.googleapis.com over https):
// only those may get the agent login's access token (mcpservers, "auth": "google").
func IsWorkspaceMCP(rawURL string) bool {
	rest, ok := strings.CutPrefix(rawURL, "https://")
	if !ok {
		return false
	}
	host := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		host = rest[:i]
	}
	return strings.HasSuffix(host, ".googleapis.com") && !strings.ContainsAny(host, "@:")
}

// Workspace calls the hosted MCP servers with the agent login's access token.
type Workspace struct {
	login     *Account // the agentic client's login
	endpoints map[string]string
	mu        sync.Mutex
	clients   map[string]*product
	approval  map[string]bool      // "product tool": the server wants the user's approval (ErrNeedsApproval)
	spent     map[string]time.Time // product -> when its daily limit starts anew (ErrDailyLimit)
}

// ErrDailyLimit: the product's MCP server takes 5000 tools/call requests a day and Cloud project
// (Standard Tier, refused ones included, from midnight Pacific Time) and these are used up
// (HTTP 429, seen every afternoon from 2026-12-10). Nothing was done; the product is not asked
// again before the reset, and goes over REST, which has no such limit, while that is allowed.
var ErrDailyLimit = errors.New("Error: Google's daily request limit for the assistant is used up")

// dailyLimit: the server's answer says so (a limit per minute passes by itself).
func dailyLimit(text string) bool {
	return strings.Contains(text, "Quota exceeded") && strings.Contains(text, "per day")
}

// quotaReset: the next midnight Pacific Time. Without daylight saving (the devices may lack the
// time zone data): in summer an hour late.
func quotaReset(now time.Time) time.Time {
	p := now.In(time.FixedZone("PST", -8*3600))
	return time.Date(p.Year(), p.Month(), p.Day()+1, 0, 0, 0, 0, p.Location())
}

func (w *Workspace) limitReached(productName string) error {
	w.mu.Lock()
	until := w.spent[productName]
	w.mu.Unlock()
	if !time.Now().Before(until) {
		return nil
	}
	return fmt.Errorf("%w (Google %s, until %s)", ErrDailyLimit, productName, until.In(time.Local).Format("15:04"))
}

func (w *Workspace) limitHit(productName string) error {
	until := quotaReset(time.Now())
	log.Printf("[Google] MCP %s: the daily limit is used up, not asked again before %s", productName,
		until.In(time.Local).Format("2006-01-02 15:04"))
	w.mu.Lock()
	w.spent[productName] = until
	w.mu.Unlock()
	return w.limitReached(productName)
}

// ErrNeedsApproval: Google's MCP server refused the tool without doing anything, as it wants the
// user's approval by form elicitation (JSON-RPC error -32021, requiredCapabilities
// elicitation.form), which a spoken conversation cannot give. Seen 2026-12-03 on /mcp/v1self for
// Calendar create_event and Gmail get_message/get_thread (and search_threads withholds every
// thread), though v1self is said to leave out the tools that need an approval. The feature goes
// over REST while that is allowed (RESTInstead); the tool is remembered and not asked again until
// the assistant restarts.
var ErrNeedsApproval = errors.New("Error: Google wants the user to approve this in a browser, " +
	"which the assistant cannot do here; tell the user to do it in the Google app")

// RESTInstead: the MCP server refused without doing anything (ErrNeedsApproval, ErrDailyLimit) and
// the REST APIs may still serve the feature.
func RESTInstead(err error) bool {
	return (errors.Is(err, ErrNeedsApproval) || errors.Is(err, ErrDailyLimit)) && restAllowed(time.Now())
}

func (w *Workspace) needsApproval(productName, tool string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.approval[productName+" "+tool]
}

type product struct {
	mu     sync.Mutex // one request at a time per server
	client *mcp.Client
}

func newWorkspace(login *Account) *Workspace {
	return &Workspace{login: login, endpoints: mcpEndpoints, clients: map[string]*product{},
		approval: map[string]bool{}, spent: map[string]time.Time{}}
}

// Token: the agent login's access token, refreshed shortly before it expires (shared by all
// products and by MCP servers in mcp.json with "auth": "google"). renew: the last one was refused.
func (w *Workspace) Token(ctx context.Context, renew bool) (string, error) {
	if renew {
		w.login.mu.Lock()
		delete(w.login.tokens, w.login.creds.RefreshToken)
		w.login.mu.Unlock()
	}
	return w.login.accessToken(ctx, "")
}

func (w *Workspace) product(name string) (*product, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if p := w.clients[name]; p != nil {
		return p, nil
	}
	endpoint := w.endpoints[name]
	if endpoint == "" {
		return nil, fmt.Errorf("Error: no Google MCP server for %s", name)
	}
	timeout := time.Duration(prompts.Int("GOOGLE_MCP_TIMEOUT_MS", 60000)) * time.Millisecond
	c := mcp.NewClient(endpoint, "", timeout)
	c.TokenSource = w.Token
	c.Lenient = true // the 2026-07 protocol has no sessions: initialize may be refused
	c.MaxReply = int64(prompts.Int("MCP_REPLY_BYTES", 512*1024))
	p := &product{client: c}
	w.clients[name] = p
	return p, nil
}

// Call runs the tool of the product's server; its structured result (or its text read as JSON) as
// a map. Errors start with "Error: " like every text for the model.
func (w *Workspace) Call(ctx context.Context, productName, tool string, args map[string]any) (map[string]any, error) {
	if w.needsApproval(productName, tool) {
		return nil, ErrNeedsApproval
	}
	if err := w.limitReached(productName); err != nil {
		return nil, err
	}
	p, err := w.product(productName)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	r, err := p.client.CallToolResult(ctx, tool, args)
	p.mu.Unlock()
	if err != nil && strings.Contains(err.Error(), `"code":-32021`) {
		log.Printf("[Google] MCP %s %s wants the user's approval (form elicitation): REST while allowed", productName, tool)
		w.mu.Lock()
		w.approval[productName+" "+tool] = true
		w.mu.Unlock()
		return nil, ErrNeedsApproval
	}
	if err != nil && dailyLimit(err.Error()) || err == nil && r.IsError && dailyLimit(r.Text) {
		return nil, w.limitHit(productName)
	}
	if err != nil {
		if i := strings.Index(err.Error(), "Error: "); i >= 0 { // the login's own texts (maybe behind "initialize: ")
			return nil, errors.New(err.Error()[i:])
		}
		log.Printf("[Google] MCP %s %s: %v", productName, tool, err)
		return nil, fmt.Errorf("Error: Google %s not reachable (%v)", productName, err)
	}
	if r.IsError {
		return nil, fmt.Errorf("Error: Google %s: %s", productName, strings.TrimSpace(r.Text))
	}
	var out map[string]any
	if len(r.Structured) > 0 {
		if json.Unmarshal(r.Structured, &out) == nil {
			return out, nil
		}
	}
	text := strings.TrimSpace(r.Text)
	if text == "" { // e.g. trash_file: an empty answer is success
		return map[string]any{}, nil
	}
	if json.Unmarshal([]byte(text), &out) == nil {
		return out, nil
	}
	return map[string]any{"text": text}, nil
}

// errAgentLogin: after GOOGLE_REST_UNTIL the MCP-mapped features need the agentic login.
var errAgentLogin = errors.New("Error: Google now needs the assistant's agent login (Google's MCP servers); the admin " +
	"logs in with tools/google_auth.py --mcp or the link google_login sends. Tell the user so.")

// restAllowed: the REST APIs may still serve what the MCP servers cover (until GOOGLE_REST_UNTIL;
// before the clock is set: yes).
func restAllowed(now time.Time) bool {
	until := prompts.TextOr("GOOGLE_REST_UNTIL", "2027-02-01")
	return now.Year() < 2024 || now.Format("2006-01-02") < until
}

// workspaceFor: workspace, but nil (REST) for a feature whose tool wants the user's approval
// (ErrNeedsApproval) or whose product's daily limit is used up, while REST is allowed.
func (a *Account) workspaceFor(productName, tool string) (*Workspace, error) {
	ws, err := a.workspace()
	if ws != nil && (ws.needsApproval(productName, tool) || ws.limitReached(productName) != nil) && restAllowed(time.Now()) {
		return nil, nil
	}
	return ws, err
}

// workspace: the MCP servers when the agentic client has a login; nil (REST) without one until
// GOOGLE_REST_UNTIL, then errAgentLogin.
func (a *Account) workspace() (*Workspace, error) {
	if a.ws != nil && a.agent.hasLogin() {
		return a.ws, nil
	}
	if restAllowed(time.Now()) {
		return nil, nil
	}
	if a.ws != nil && a.agent.renewable() {
		a.agent.mu.Lock()
		a.agent.LoginNeeded = true // loginWork sends the link
		a.agent.mu.Unlock()
	}
	return nil, errAgentLogin
}

// MCP: the hosted MCP servers for the account's own data (Gmail in mailwatch): nil = REST (no
// agent login yet, until GOOGLE_REST_UNTIL); an error after that date without an agent login.
func (a *Account) MCP() (*Workspace, error) { return a.workspace() }

// SetMCPEndpoints points every product's MCP server and the token endpoint elsewhere (tests;
// "" keeps the token endpoint).
func (a *Account) SetMCPEndpoints(mcpURL, tokenEndpoint string) {
	if a.ws == nil {
		return
	}
	a.ws.endpoints = map[string]string{}
	for name := range mcpEndpoints {
		a.ws.endpoints[name] = mcpURL
	}
	if tokenEndpoint != "" {
		tokenURL = tokenEndpoint
	}
}

// SetAgentRefreshToken keeps the agent login (from the primary's google_agent.json); nothing
// without an agentic client.
func (a *Account) SetAgentRefreshToken(refresh string, web bool) error {
	if a.agent == nil {
		return nil
	}
	return a.agent.SetRefreshToken(refresh, web)
}

// Agentic: the agentic client is set up and logged in (its features run over MCP).
func (a *Account) Agentic() bool { return a.ws != nil && a.agent.hasLogin() }

// AgentToken: the agent login's access token for further MCP servers of Google's (mcpservers,
// "auth": "google"); nil without an agentic client.
func (a *Account) AgentToken() func(ctx context.Context, renew bool) (string, error) {
	if a.ws == nil {
		return nil
	}
	return a.ws.Token
}

// syncAgent gives the agent login the account's hooks (they are set after New).
func (a *Account) syncAgent() {
	if a.agent != nil {
		a.agent.Hooks = a.Hooks
	}
}

// mcpCall: one tool call with a call's budget.
func (w *Workspace) mcpCall(productName, tool string, args map[string]any) (map[string]any, error) {
	ctx, cancel := callContext()
	defer cancel()
	return w.Call(ctx, productName, tool, args)
}

// listOf: the first of the keys that holds a list (Google's answers name it per tool: events,
// taskLists, tasks, calendars, threads, labels, results ...).
func listOf(v map[string]any, keys ...string) []any {
	for _, k := range keys {
		if l, ok := v[k].([]any); ok {
			return l
		}
	}
	return nil
}
