package websearch

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"echo-assistant/internal/store"
	"echo-assistant/internal/tools"
)

type fakeTavily struct {
	plan, paid int
	down       bool
	reads      int
}

// testBudget: a budget on a clock of the test's own, against a stand-in for Tavily's /usage.
func testBudget(t *testing.T, f *fakeTavily) (*Budget, *time.Time) {
	t.Helper()
	store.Dir = t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.reads++
		if r.Method != "GET" || r.URL.Path != "/usage" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		if f.down {
			w.WriteHeader(503)
			return
		}
		fmt.Fprintf(w, `{"key":{"usage":1},"account":{"plan_usage":%d,"plan_limit":1000,"paygo_usage":%d,"paygo_limit":null}}`, f.plan, f.paid)
	}))
	t.Cleanup(server.Close)
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	b := newBudget("k")
	b.base, b.now = server.URL, func() time.Time { return now }
	return b, &now
}

func refusedCall(out string) bool { return strings.HasPrefix(out, "Error: the month's budget") }

func TestBudgetLimitAndGrant(t *testing.T) {
	f := &fakeTavily{plan: 1000, paid: 1249} // $9.99
	b, now := testBudget(t, f)
	var warned []string
	b.Warn = func(text string) { warned = append(warned, text) }
	chat := tools.Context{Origin: "Telegram", Asked: *now}
	if out := b.spend(1, "web_search", chat); out != "" {
		t.Fatalf("within the budget: %q", out)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "10 $") {
		t.Errorf("warning at 80 %%: %q", warned)
	}
	out := b.spend(2, "web_search", chat)
	if !refusedCall(out) || !strings.Contains(out, "ask whether") {
		t.Fatalf("over the budget: %q", out)
	}
	// the model may not answer for the user: not in the same run
	if out := b.allow(nil, chat); !strings.HasPrefix(out, "Error") {
		t.Fatalf("allowed without an answer: %q", out)
	}
	*now = now.Add(20 * time.Second)
	chat.Asked = *now // the user's yes
	*now = now.Add(time.Second)
	if out := b.allow(nil, chat); !strings.HasPrefix(out, "Allowed: up to $15") {
		t.Fatalf("not allowed after the yes: %q", out)
	}
	if out := b.spend(2, "web_search", chat); out != "" {
		t.Fatalf("after the yes: %q", out)
	}
	if out := b.allow(nil, chat); !strings.HasPrefix(out, "Not needed") {
		t.Errorf("a second grant: %q", out)
	}
	if len(warned) != 1 {
		t.Errorf("warned %d times", len(warned))
	}
	// kept over a restart
	again := newBudget("k")
	again.base, again.now = b.base, b.now
	again.refresh(usageEvery)
	if again.doc.Granted != 5 {
		t.Errorf("after a restart: %+v", again.doc)
	}
	// a new month at Tavily ends the grant
	f.plan, f.paid = 3, 0
	*now = now.Add(time.Hour)
	b.refresh(usageEvery)
	if b.doc.Granted != 0 || b.doc.paid() != 0 {
		t.Errorf("new month: %+v", b.doc)
	}
}

func TestBudgetOldQuestion(t *testing.T) {
	b, now := testBudget(t, &fakeTavily{plan: 1000, paid: 2000})
	b.spend(1, "web_search", tools.Context{Origin: "Telegram", Asked: *now})
	*now = now.Add(2 * time.Hour)
	ctx := tools.Context{Origin: "Telegram", Asked: *now}
	if out := b.allow(nil, ctx); !strings.HasPrefix(out, "Error") {
		t.Errorf("a yes to a question of two hours ago: %q", out)
	}
	*now = now.Add(time.Minute)
	ctx.Asked = *now
	if out := b.allow(nil, ctx); !strings.HasPrefix(out, "Allowed") {
		t.Errorf("asked again and answered: %q", out)
	}
}

// Scheduled tasks, mails, events and background runs cannot allow themselves anything.
func TestBudgetNobodyThere(t *testing.T) {
	b, now := testBudget(t, &fakeTavily{plan: 1000, paid: 2000})
	task := tools.Context{Channel: tools.Agent, Origin: "geplante Aufgabe"}
	if out := b.spend(1, "web_search", task); !refusedCall(out) || strings.Contains(out, "allow_web_search") {
		t.Errorf("refusal in a task: %q", out)
	}
	*now = now.Add(time.Minute)
	if out := b.allow(nil, task); !strings.HasPrefix(out, "Error: only the user") || b.doc.Granted != 0 {
		t.Errorf("a task allowed itself: %q %+v", out, b.doc)
	}
}

// The free plan is used up first, and other devices' searches count: Tavily's figures are the truth.
func TestBudgetFreePlan(t *testing.T) {
	f := &fakeTavily{plan: 990}
	b, now := testBudget(t, f)
	ctx := tools.Context{}
	b.spend(12, "map_website", ctx)
	if got := b.doc.paid(); got != 2 {
		t.Errorf("billed %d credits, want 2", got)
	}
	b.spend(1, "web_search", ctx)
	if f.reads != 1 {
		t.Errorf("figures read %d times within %v", f.reads, usageEvery)
	}
	f.plan, f.paid = 1000, 1250 // another device
	*now = now.Add(usageEvery)
	if out := b.spend(1, "web_search", ctx); !refusedCall(out) {
		t.Errorf("others' searches not counted: %q", out)
	}
}

func TestBudgetUsageDown(t *testing.T) {
	f := &fakeTavily{down: true}
	b, _ := testBudget(t, f)
	ctx := tools.Context{}
	n := 0
	for ; n < 2000 && b.spend(10, "web_search", ctx) == ""; n += 10 {
	}
	if n != 1250 {
		t.Errorf("without Tavily's figures %d credits went out, want 1250 ($10)", n)
	}
}

// Two devices: the grant is kept by the primary and counts on both.
func TestBudgetTwoDevices(t *testing.T) {
	f := &fakeTavily{plan: 1000, paid: 1250}
	primary, now := testBudget(t, f)
	second := newBudget("k")
	second.base, second.now = primary.base, primary.now
	second.loaded, primary.loaded = true, true // one directory in this test
	reachable := false
	second.Primary = func(grant bool) (int, error) {
		if !reachable {
			return 0, errors.New("not reachable")
		}
		return primary.Serve(grant), nil
	}
	ctx := tools.Context{Origin: "Lautsprecher", Asked: *now}
	if out := second.spend(1, "web_search", ctx); !refusedCall(out) {
		t.Fatalf("second device: %q", out)
	}
	*now = now.Add(10 * time.Second)
	ctx.Asked = *now
	if out := second.allow(nil, ctx); !strings.Contains(out, "not reachable") || second.doc.Granted != 0 {
		t.Errorf("allowed without the primary: %q", out)
	}
	reachable = true
	if out := second.allow(nil, ctx); !strings.HasPrefix(out, "Allowed") {
		t.Fatalf("second device's yes: %q", out)
	}
	if primary.doc.Granted != 5 || second.doc.Granted != 5 {
		t.Errorf("granted: primary %d, second %d", primary.doc.Granted, second.doc.Granted)
	}
	if out := primary.spend(1, "web_search", tools.Context{}); out != "" {
		t.Errorf("primary after the other's yes: %q", out)
	}
}
