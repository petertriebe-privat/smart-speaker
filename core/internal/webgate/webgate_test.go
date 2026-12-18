package webgate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/fxamacker/cbor/v2"

	"echo-assistant/internal/store"
)

var b64 = base64.RawURLEncoding

// key: an authenticator with one passkey.
type key struct {
	id, handle []byte
	priv       *ecdsa.PrivateKey
	count      uint32
	origin     string // the page it believes to be on
	noUser     bool   // did not check the user (no fingerprint, no PIN)
}

func (k *key) authData(attested []byte) []byte {
	rp := sha256.Sum256([]byte("localhost"))
	flags := byte(0x01 | 0x04) // user present, verified
	if k.noUser {
		flags = 0x01
	}
	if attested != nil {
		flags |= 0x40
	}
	k.count++
	out := append(rp[:], flags)
	out = binary.BigEndian.AppendUint32(out, k.count)
	return append(out, attested...)
}

func (k *key) client(kind, challenge string) []byte {
	data, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	return data
}

type creation struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		User      struct {
			ID string `json:"id"`
		} `json:"user"`
	} `json:"publicKey"`
}

func (k *key) create(t *testing.T, o creation) map[string]any {
	t.Helper()
	var err error
	if k.priv, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		t.Fatal(err)
	}
	k.id = make([]byte, 16)
	rand.Read(k.id)
	k.handle, _ = b64.DecodeString(o.PublicKey.User.ID)
	point, err := k.priv.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	if err != nil {
		t.Fatal(err)
	}
	attested := append(make([]byte, 16), 0, byte(len(k.id)))
	attested = append(append(attested, k.id...), cose...)
	object, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": k.authData(attested)})
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{"clientDataJSON": b64.EncodeToString(k.client("webauthn.create", o.PublicKey.Challenge)),
			"attestationObject": b64.EncodeToString(object)}}
}

func (k *key) sign(challenge string) map[string]any {
	client, auth := k.client("webauthn.get", challenge), k.authData(nil)
	h := sha256.Sum256(client)
	digest := sha256.Sum256(append(bytes.Clone(auth), h[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, k.priv, digest[:])
	return map[string]any{"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{"clientDataJSON": b64.EncodeToString(client), "authenticatorData": b64.EncodeToString(auth),
			"signature": b64.EncodeToString(sig), "userHandle": b64.EncodeToString(k.handle)}}
}

// core: the assistant's side of the gateway.
type core struct {
	addr  string
	keys  net.Conn
	lines chan string
}

func (c *core) dial(t *testing.T, head string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", c.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	fmt.Fprintf(conn, "%s\n", head)
	return conn
}

func (c *core) want(t *testing.T, prefix string) string {
	t.Helper()
	for {
		select {
		case l := <-c.lines:
			if strings.HasPrefix(l, prefix) {
				return strings.TrimPrefix(l, prefix)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("the assistant got no %q", prefix)
		}
	}
}

type site struct {
	*Server
	url  string
	core *core
}

func newSite(t *testing.T) *site {
	t.Helper()
	old := store.Dir
	store.Dir = t.TempDir()
	t.Cleanup(func() { store.Dir = old })
	web, hud := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(web, "index.html"), []byte("<title>page</title>"), 0o600)
	os.WriteFile(filepath.Join(web, ".secret"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(hud, "card.html"), []byte("<script>a()</script><script src=x.js></script>"), 0o600)
	ts := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(ts.Listener.Addr().String())
	origin := "http://localhost:" + port
	s, err := New(Options{Origin: origin, WebDir: web, HUDDir: hud})
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = s.Handler()
	ts.Start()
	t.Cleanup(ts.Close)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go s.ServeCore(l)

	c := &core{addr: l.Addr().String(), lines: make(chan string, 100)}
	c.keys = c.dial(t, "keys")
	go func() {
		sc := bufio.NewScanner(c.keys)
		for sc.Scan() {
			c.lines <- sc.Text()
		}
	}()
	fmt.Fprintln(c.keys, `hello {"person":"anna","name":"Anna","assistant":"Jarvis"}`)
	for end := time.Now().Add(5 * time.Second); s.hub.owner().Person == "" && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	return &site{Server: s, url: origin, core: c}
}

// browser: a client that keeps its cookies (Go's jar sends no Secure ones over http).
type browser struct {
	site    *site
	cookies map[string]string
	headers map[string]string
}

func (s *site) browser() *browser { return &browser{site: s, cookies: map[string]string{}} }

func (b *browser) cookieHeader() string {
	var list []string
	for k, v := range b.cookies {
		list = append(list, k+"="+v)
	}
	return strings.Join(list, "; ")
}

func (b *browser) do(t *testing.T, method, path string, body, out any) int {
	t.Helper()
	data, _ := json.Marshal(body)
	req, err := http.NewRequest(method, b.site.url+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", b.cookieHeader())
	for k, v := range b.headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for _, c := range resp.Cookies() {
		if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || !strings.HasPrefix(c.Name, "__Host-") {
			t.Errorf("cookie %v is not guarded", c)
		}
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func (b *browser) signedIn(t *testing.T) bool {
	t.Helper()
	var me struct{ SignedIn bool }
	b.do(t, "GET", "/api/me", nil, &me)
	return me.SignedIn
}

// code asks for a code and reads it where the owner would.
func (b *browser) code(t *testing.T) string {
	t.Helper()
	done := make(chan string, 1)
	go func() {
		var q struct{ ID, Code string }
		for l := range b.site.core.lines {
			if rest, ok := strings.CutPrefix(l, "code "); ok {
				json.Unmarshal([]byte(rest), &q)
				fmt.Fprintf(b.site.core.keys, "code {\"id\":%q}\n", q.ID)
				done <- q.Code
				return
			}
		}
	}()
	if st := b.do(t, "POST", "/api/enrol/code", nil, nil); st != 200 {
		t.Fatalf("code: %d", st)
	}
	return <-done
}

func (b *browser) enrol(t *testing.T) *key {
	t.Helper()
	k := &key{origin: b.site.url}
	var o creation
	if st := b.do(t, "POST", "/api/enrol/begin", map[string]string{"code": b.code(t)}, &o); st != 200 {
		t.Fatalf("begin: %d", st)
	}
	if st := b.do(t, "POST", "/api/enrol/finish", k.create(t, o), nil); st != 200 {
		t.Fatalf("finish: %d", st)
	}
	return k
}

func (b *browser) challenge(t *testing.T) string {
	t.Helper()
	var o struct {
		PublicKey struct{ Challenge string } `json:"publicKey"`
	}
	b.do(t, "POST", "/api/login/begin", nil, &o)
	return o.PublicKey.Challenge
}

func TestSigningIn(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	if b.signedIn(t) {
		t.Fatal("signed in without anything")
	}
	k := b.enrol(t)
	if !b.signedIn(t) {
		t.Fatal("not signed in after enrolling")
	}
	if b.do(t, "POST", "/api/logout", nil, nil); b.signedIn(t) {
		t.Fatal("still signed in")
	}

	other := s.browser()
	answer := k.sign(other.challenge(t))
	thief := s.browser()
	thief.challenge(t)
	if st := thief.do(t, "POST", "/api/login/finish", answer, nil); st != 403 {
		t.Errorf("an answer to another browser's challenge: %d", st)
	}
	flow := other.cookies[flowCookie]
	if st := other.do(t, "POST", "/api/login/finish", answer, nil); st != 200 || !other.signedIn(t) {
		t.Fatalf("sign-in: %d", st)
	}
	replay := s.browser()
	replay.cookies[flowCookie] = flow
	if st := replay.do(t, "POST", "/api/login/finish", answer, nil); st != 403 {
		t.Errorf("the same answer again: %d", st)
	}

	// A new start of the gateway knows the passkey and the session, and no token in the clear.
	a, err := newAuth(s.url, "x")
	if err != nil || a.check(other.cookies[sessionCookie]) == nil {
		t.Errorf("after a restart: %v", err)
	}
	if data, _ := store.Read(authFile); bytes.Contains(data, []byte(other.cookies[sessionCookie])) {
		t.Error("the session's token is in the file")
	}
}

func TestSigningInRefused(t *testing.T) {
	s := newSite(t)
	k := s.browser().enrol(t)
	for name, change := range map[string]func(k *key){
		"another page":  func(k *key) { k.origin = "https://evil.example" },
		"no user check": func(k *key) { k.noUser = true },
		"another key":   func(k *key) { k.priv, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader) },
		"unknown user":  func(k *key) { k.handle = make([]byte, 32) },
		"copied":        func(k *key) { k.count = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			bad := *k
			change(&bad)
			b := s.browser()
			if st := b.do(t, "POST", "/api/login/finish", bad.sign(b.challenge(t)), nil); st != 403 || b.signedIn(t) {
				t.Errorf("status %d, signed in %v", st, b.signedIn(t))
			}
		})
	}
}

func TestCode(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	code := b.code(t)
	if st := s.browser().do(t, "POST", "/api/enrol/code", nil, nil); st != 429 {
		t.Errorf("a second code at once: %d", st)
	}
	begin := func(b *browser, code string) int {
		return b.do(t, "POST", "/api/enrol/begin", map[string]string{"code": code}, nil)
	}
	if st := begin(s.browser(), code); st != 403 {
		t.Errorf("the right code in another browser: %d", st)
	}
	if st := b.do(t, "POST", "/api/enrol/finish", map[string]string{}, nil); st != 403 {
		t.Errorf("finish without the code: %d", st)
	}
	s.auth.codes = nil
	b = s.browser()
	code = b.code(t)
	wrong := "00000000"
	if code == wrong {
		wrong = "00000001"
	}
	for range codeTries {
		if st := begin(b, wrong); st != 403 {
			t.Errorf("wrong code: %d", st)
		}
	}
	if st := begin(b, code); st != 403 {
		t.Errorf("the right code after too many tries: %d", st)
	}
	s.auth.codes = nil
	b = s.browser()
	code = b.code(t)
	s.auth.mu.Lock()
	s.auth.now = func() time.Time { return time.Now().Add(flowTTL + time.Second) }
	s.auth.mu.Unlock()
	if st := begin(b, code); st != 403 {
		t.Errorf("an old code: %d", st)
	}
}

func TestSessionEnds(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	b.enrol(t)
	at := func(d time.Duration) {
		s.auth.mu.Lock()
		s.auth.now = func() time.Time { return time.Now().Add(d) }
		s.auth.mu.Unlock()
	}
	for d := time.Duration(0); d < sessionMax; d += sessionIdle - time.Hour {
		if at(d); !b.signedIn(t) {
			t.Fatalf("signed out after %v in use", d)
		}
	}
	if at(sessionMax + time.Hour); b.signedIn(t) {
		t.Error("signed in for ever")
	}
}

func TestPages(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	for path, want := range map[string]int{"/": 200, "/index.html": 301, "/.secret": 404, "/nothing": 404, "/hud/": 404,
		"/hud/card.html": 200, "/hud/../webgate.json": 404, "/api/devices": 401, "/ws": 401} {
		req, _ := http.NewRequest("GET", s.url+path, nil)
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want && (want != 404 || resp.StatusCode != 307 && resp.StatusCode != 301) {
			t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
		}
		if resp.Header.Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no policy", path)
		}
	}
	b.enrol(t)
	b.headers = map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}
	if st := b.do(t, "POST", "/api/logout", nil, nil); st != 403 {
		t.Errorf("a foreign page signs out: %d", st)
	}
	req, _ := http.NewRequest("GET", s.url+"/", nil)
	req.Host = "evil.example"
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("another host: %v %v", resp, err)
	}
	if csp := s.hudCSP; !strings.Contains(csp, "'sha256-") || strings.Contains(csp, "script-src 'self' 'unsafe") {
		t.Errorf("policy %s", csp)
	}
}

// page: an open WebSocket.
type page struct {
	ws *websocket.Conn
}

func (b *browser) open(t *testing.T) *page {
	t.Helper()
	ws, _, err := websocket.Dial(context.Background(), b.site.url+"/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {b.cookieHeader()}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	return &page{ws}
}

func (p *page) send(t *testing.T, kind websocket.MessageType, data string) {
	t.Helper()
	if err := p.ws.Write(context.Background(), kind, []byte(data)); err != nil {
		t.Fatal(err)
	}
}

// want reads until a message of kind ("binary" = sound); nil when the page is closed first.
func (p *page) want(t *testing.T, kind string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		typ, data, err := p.ws.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				t.Fatalf("no %s", kind)
			}
			return nil
		}
		if typ == websocket.MessageBinary {
			if kind == "binary" {
				return map[string]any{"data": data}
			}
			continue
		}
		var m map[string]any
		json.Unmarshal(data, &m)
		if m["t"] == kind {
			return m
		}
	}
}

func TestChatLines(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	b.enrol(t)
	p := b.open(t)
	s.core.want(t, "console 1")
	// Whoever the page says it is, the session decides.
	p.send(t, websocket.MessageText, `{"t":"chat","op":"send","text":"a\nb","person":"ben","PERSON":"ben","Client":"x"}`)
	line := s.core.want(t, "chat ")
	var r struct{ Op, Person, Client, Text string }
	if err := json.Unmarshal([]byte(line), &r); err != nil || r.Person != "anna" || r.Client == "x" || r.Text != "a\nb" ||
		strings.Contains(line, "ben") {
		t.Fatalf("line %s (%v)", line, err)
	}
	fmt.Fprintf(s.core.keys, "chat {\"event\":\"list\",\"person\":\"ben\"}\n")
	fmt.Fprintf(s.core.keys, "chat {\"event\":\"list\",\"person\":\"anna\",\"client\":\"someone else\"}\n")
	fmt.Fprintf(s.core.keys, "chat {\"event\":\"done\",\"person\":\"anna\"}\n")
	if e := p.want(t, "chat")["event"].(map[string]any); e["event"] != "done" {
		t.Errorf("got %v", e)
	}
	// Signing out closes the open page.
	b.do(t, "POST", "/api/logout", nil, nil)
	if m := p.want(t, "never"); m != nil {
		t.Errorf("still open: %v", m)
	}
	s.core.want(t, "console 0")
}

// A question goes to its person's pages only, and the session says who clicked.
func TestApproval(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	b.enrol(t)
	p := b.open(t)
	s.core.want(t, "console 1")
	fmt.Fprintln(s.core.keys, `ask {"id":"q1","person":"ben","title":"x"}`)
	fmt.Fprintln(s.core.keys, `ask {"id":"q2","person":"anna","title":"Anrufen"}`)
	if q := p.want(t, "ask")["ask"].(map[string]any); q["id"] != "q2" {
		t.Errorf("got %v", q)
	}
	p.send(t, websocket.MessageText, `{"t":"approve","id":"q2","yes":"1"}`) // not a boolean: nothing
	p.send(t, websocket.MessageText, `{"t":"approve","id":"q2","yes":true,"person":"ben"}`)
	var a struct {
		Person, ID string
		Yes        bool
	}
	line := s.core.want(t, "approve ")
	if err := json.Unmarshal([]byte(line), &a); err != nil || a.Person != "anna" || a.ID != "q2" || !a.Yes {
		t.Errorf("line %s", line)
	}
}

func TestProfiles(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	b.enrol(t)
	p := b.open(t)
	s.core.want(t, "console 1")
	fmt.Fprintln(s.core.keys, `profiles {"chosen":"a","list":[]}`)
	p.want(t, "profiles")
	later := b.open(t) // a page that opens afterwards gets them too
	if m := later.want(t, "profiles")["profiles"].(map[string]any); m["chosen"] != "a" {
		t.Errorf("got %v", m)
	}
	p.send(t, websocket.MessageText, `{"t":"profile","id":"b\nend"}`) // not a line of its own
	p.send(t, websocket.MessageText, `{"t":"profile","id":"b"}`)
	if line := s.core.want(t, "profile "); strings.TrimSpace(strings.TrimPrefix(line, "profile ")) != "b" {
		t.Errorf("line %q", line)
	}
}

func TestForeignSocket(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	b.enrol(t)
	_, resp, err := websocket.Dial(context.Background(), s.url+"/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {b.cookieHeader()}, "Origin": {"https://evil.example"}}})
	if err == nil || resp == nil || resp.StatusCode != 403 {
		t.Errorf("a foreign page's socket: %v", err)
	}
}

func TestVoice(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	b.enrol(t)
	first, second := b.open(t), b.open(t)
	first.want(t, "hello")
	second.want(t, "hello")
	mic := s.core.dial(t, "mic")
	pcm := strings.Repeat("\x01\x02", 320)

	first.send(t, websocket.MessageText, `{"t":"voice","line":"rm -rf"}`)
	first.send(t, websocket.MessageText, `{"t":"voice","line":"hold 1"}`)
	if who := s.core.want(t, "person "); who != "anna" {
		t.Errorf("person %q", who)
	}
	s.core.want(t, "hold 1")
	fmt.Fprintln(s.core.keys, "mic 1")
	first.want(t, "mic")
	second.send(t, websocket.MessageBinary, strings.Repeat("\x07\x07", 320)) // not its turn
	first.send(t, websocket.MessageBinary, pcm)
	heard, quiet := make([]byte, 640), string(make([]byte, 640))
	mic.SetReadDeadline(time.Now().Add(5 * time.Second))
	listen := func() string {
		t.Helper()
		if _, err := io.ReadFull(mic, heard); err != nil {
			t.Fatalf("microphone: %v", err)
		}
		return string(heard)
	}
	got := listen()
	for got == quiet { // silence until somebody speaks
		got = listen()
	}
	if got != pcm {
		t.Fatal("the assistant hears something else")
	}
	if listen() != quiet {
		t.Error("no silence after the words")
	}

	// Sound goes to the page that talks, at its own speed.
	play := s.core.dial(t, "play 24000 1 voice")
	began := time.Now()
	go play.Write(make([]byte, 24000*2)) // a second
	if m := first.want(t, "play"); m["rate"] != 24000.0 {
		t.Errorf("play %v", m)
	}
	for n := 0; n < 48000; {
		n += len(first.want(t, "binary")["data"].([]byte)) - 1
	}
	if d := time.Since(began); d < 400*time.Millisecond || d > 2*time.Second {
		t.Errorf("a second of sound went out in %v", d)
	}
	play.Close()
	first.want(t, "stop")

	// The second page takes over; closing it ends the conversation.
	second.send(t, websocket.MessageText, `{"t":"voice","line":"hold 0"}`) // without a press: nothing
	second.send(t, websocket.MessageText, `{"t":"voice","line":"tap"}`)
	first.want(t, "taken")
	if l := s.core.want(t, ""); l != "person anna" {
		t.Errorf("first came %q", l)
	}
	s.core.want(t, "tap")
	if m := second.want(t, "mic"); m["on"] != true {
		t.Errorf("mic %v", m)
	}
	second.ws.CloseNow()
	s.core.want(t, "end")
	s.core.want(t, "person")
}

// TestCoreGone: without the assistant the page says so, and it works again when it is back.
func TestCoreGone(t *testing.T) {
	s := newSite(t)
	b := s.browser()
	b.enrol(t)
	p := b.open(t)
	p.want(t, "hello")
	s.core.keys.Close()
	if m := p.want(t, "hello"); m["core"] != false {
		t.Errorf("hello %v", m)
	}
	p.send(t, websocket.MessageText, `{"t":"chat","op":"send","text":"x","ref":"r"}`)
	if e := p.want(t, "chat")["event"].(map[string]any); e["event"] != "error" || e["ref"] != "r" {
		t.Errorf("event %v", e)
	}
	back := s.core.dial(t, "keys")
	fmt.Fprintln(back, `hello {"person":"anna","name":"Anna","assistant":"Jarvis"}`)
	if m := p.want(t, "hello"); m["core"] != true {
		t.Errorf("hello %v", m)
	}
}

func TestOrigin(t *testing.T) {
	for _, origin := range []string{"http://assistant.example", "https://a.example/path", "assistant.example", ""} {
		if _, err := New(Options{Origin: origin}); err == nil {
			t.Errorf("%q was taken", origin)
		}
	}
}
