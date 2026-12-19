// Package webgate: the assistant's page in the browser (devices/web). It is the only part that the
// internet reaches (behind a reverse proxy with TLS): it signs people in with passkeys (auth.go)
// and joins their pages with the assistant on the same machine (hub.go). It holds no keys of the
// household, so a hole here is not a hole in everything.
package webgate

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	sessionCookie = "__Host-session"
	flowCookie    = "__Host-flow"
	bodyMax       = 64 << 10
)

// Options of the gateway.
type Options struct {
	Origin string // the page's address, "https://assistant.example.org"
	WebDir string // devices/web/static
	HUDDir string // the HUD shared with the Android apps: devices/android/shared/src/main/assets
	// LogCode writes sign-in codes to the log instead of sending them: for trying it out on the
	// PC, or when the messenger is out of order.
	LogCode bool
	// Owner, with LogCode: who signs up while no assistant is connected ("" = only with one).
	Owner string
}

// Server of the page.
type Server struct {
	opts   Options
	host   string
	auth   *auth
	hub    *hub
	hudCSP string
}

// New prepares the server; the state (passkeys, sessions) is in store.Dir.
func New(o Options) (*Server, error) {
	u, err := url.Parse(o.Origin)
	if err != nil || u.Host == "" || u.Path != "" {
		return nil, errors.New("the origin is an address without a path, https://assistant.example.org")
	}
	if u.Scheme != "https" && u.Hostname() != "localhost" {
		return nil, errors.New("without https only localhost: passkeys and the microphone need it")
	}
	a, err := newAuth(o.Origin, "Assistent")
	if err != nil {
		return nil, err
	}
	s := &Server{opts: o, host: u.Host, auth: a, hub: newHub()}
	page, err := os.ReadFile(filepath.Join(o.HUDDir, "card.html"))
	if err != nil {
		return nil, err
	}
	s.hudCSP = hudPolicy(page)
	if _, err := os.Stat(filepath.Join(o.WebDir, "index.html")); err != nil {
		return nil, err
	}
	return s, nil
}

// ServeCore takes the assistant's connections; l must not be reachable from outside.
func (s *Server) ServeCore(l net.Listener) error { return s.hub.serveCore(l) }

// Watch closes pages whose session ran out, until ctx ends.
func (s *Server) Watch(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.drop()
		}
	}
}

func (s *Server) drop() {
	s.hub.dropSessions(func(hash string) bool { return s.auth.checkHash(hash) != nil })
}

// pagePolicy: the chat loads nothing from elsewhere. An answer can carry text from mails and web
// pages; a picture's address in it would be a way out for what else is in the conversation.
const pagePolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; " +
	"font-src 'self'; media-src 'self'; connect-src 'self'; frame-src 'self'; worker-src 'self'; manifest-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

var inlineScript = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// hudPolicy: the HUD in its frame shows cards with pictures and videos from the web; its inline
// script is let in by its hash.
func hudPolicy(page []byte) string {
	scripts := "'self'"
	for _, m := range inlineScript.FindAllSubmatch(page, -1) {
		h := sha256.Sum256(m[1])
		scripts += " 'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'"
	}
	return "default-src 'none'; script-src " + scripts + "; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; " +
		"media-src https:; font-src 'self'; connect-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
}

// Handler of everything the browser asks for.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", s.me)
	mux.HandleFunc("POST /api/login/begin", s.loginBegin)
	mux.HandleFunc("POST /api/login/finish", s.loginFinish)
	mux.HandleFunc("POST /api/enrol/code", s.enrolCode)
	mux.HandleFunc("POST /api/enrol/begin", s.enrolBegin)
	mux.HandleFunc("POST /api/enrol/finish", s.enrolFinish)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("GET /api/devices", s.devices)
	mux.HandleFunc("DELETE /api/devices/{id}", s.deviceRemove)
	mux.HandleFunc("GET /ws", s.socket)
	mux.Handle("GET /hud/", http.StripPrefix("/hud", files(s.opts.HUDDir)))
	mux.Handle("GET /", files(s.opts.WebDir))
	// Writing requests of other pages are refused (Sec-Fetch-Site / Origin), beside the cookies'
	// SameSite=Strict.
	guarded := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != s.host {
			http.Error(w, "unknown host", http.StatusMisdirectedRequest)
			return
		}
		h := w.Header()
		if strings.HasPrefix(r.URL.Path, "/hud/") {
			h.Set("Content-Security-Policy", s.hudCSP)
		} else {
			h.Set("Content-Security-Policy", pagePolicy)
		}
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "microphone=(self), camera=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cache-Control", "no-cache") // asked again each time (Last-Modified): an update shows at once
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
			r.Body = http.MaxBytesReader(w, r.Body, bodyMax)
		}
		guarded.ServeHTTP(w, r)
	})
}

// files serves a directory's files, without listings and hidden files.
func files(dir string) http.Handler {
	tree := os.DirFS(dir) // knows no way out of the directory
	server := http.FileServerFS(tree)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		file := p
		if strings.HasSuffix(p, "/") {
			file += "index.html"
		}
		st, err := fs.Stat(tree, strings.TrimPrefix(path.Clean("/"+file), "/"))
		if strings.Contains(p, "/.") || err != nil || st.IsDir() {
			http.NotFound(w, r)
			return
		}
		server.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": text})
}

func setCookie(w http.ResponseWriter, name, value string, age time.Duration) {
	c := &http.Cookie{Name: name, Value: value, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(age / time.Second)}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

func cookie(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

func (s *Server) session(r *http.Request) *session { return s.auth.check(cookie(r, sessionCookie)) }

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	o := s.hub.owner()
	out := map[string]any{"assistant": o.Assistant, "signedIn": false}
	if ses := s.session(r); ses != nil {
		out["signedIn"] = true
	}
	reply(w, out)
}

func (s *Server) loginBegin(w http.ResponseWriter, r *http.Request) {
	options, token, err := s.auth.beginLogin()
	if err != nil {
		refuse(w, http.StatusTooManyRequests, err.Error())
		return
	}
	setCookie(w, flowCookie, token, flowTTL)
	reply(w, options)
}

func (s *Server) loginFinish(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		refuse(w, http.StatusBadRequest, errPasskey.Error())
		return
	}
	token, err := s.auth.finishLogin(cookie(r, flowCookie), body)
	s.signedIn(w, token, err)
}

func (s *Server) signedIn(w http.ResponseWriter, token string, err error) {
	setCookie(w, flowCookie, "", 0)
	if err != nil {
		refuse(w, http.StatusForbidden, err.Error())
		return
	}
	setCookie(w, sessionCookie, token, sessionMax)
	reply(w, map[string]bool{"ok": true})
}

// deviceName: the browser in words, from its User-Agent.
func deviceName(agent string) string {
	pick := func(list [][2]string) string {
		for _, e := range list {
			if strings.Contains(agent, e[0]) {
				return e[1]
			}
		}
		return "unbekannt"
	}
	return pick([][2]string{{"Edg", "Edge"}, {"OPR/", "Opera"}, {"SamsungBrowser", "Samsung Internet"},
		{"Firefox", "Firefox"}, {"Chrome", "Chrome"}, {"Safari", "Safari"}}) + " auf " +
		pick([][2]string{{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Windows", "Windows"},
			{"Mac OS", "Mac"}, {"CrOS", "Chromebook"}, {"Linux", "Linux"}})
}

func (s *Server) enrolCode(w http.ResponseWriter, r *http.Request) {
	o := s.hub.owner()
	if o.Person == "" && s.opts.LogCode && s.opts.Owner != "" {
		o.Person, o.Name = s.opts.Owner, s.opts.Owner
	}
	if o.Person == "" {
		refuse(w, http.StatusServiceUnavailable, "Der Assistent ist gerade nicht erreichbar.")
		return
	}
	code, token, err := s.auth.newCode(o.Person, o.Name)
	if err != nil {
		refuse(w, http.StatusTooManyRequests, err.Error())
		return
	}
	if s.opts.LogCode {
		log.Printf("[Gate] sign-in code: %s", code)
	} else {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if err := s.hub.sendCode(ctx, code, deviceName(r.UserAgent())); err != nil {
			log.Printf("[Gate] sign-in code: %v", err)
			refuse(w, http.StatusBadGateway, "Der Code konnte nicht verschickt werden.")
			return
		}
	}
	setCookie(w, flowCookie, token, flowTTL)
	reply(w, map[string]bool{"ok": true})
}

func (s *Server) enrolBegin(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Code string `json:"code"`
	}
	if json.NewDecoder(r.Body).Decode(&q) != nil {
		refuse(w, http.StatusBadRequest, errCode.Error())
		return
	}
	options, err := s.auth.beginEnrol(cookie(r, flowCookie), strings.ReplaceAll(strings.TrimSpace(q.Code), " ", ""))
	if err != nil {
		refuse(w, http.StatusForbidden, err.Error())
		return
	}
	reply(w, options)
}

func (s *Server) enrolFinish(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		refuse(w, http.StatusBadRequest, errPasskey.Error())
		return
	}
	token, err := s.auth.finishEnrol(cookie(r, flowCookie), deviceName(r.UserAgent()), body)
	s.signedIn(w, token, err)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if ses := s.session(r); ses != nil {
		s.auth.close(ses.Hash)
		s.drop()
	}
	setCookie(w, sessionCookie, "", 0)
	reply(w, map[string]bool{"ok": true})
}

func (s *Server) devices(w http.ResponseWriter, r *http.Request) {
	ses := s.session(r)
	if ses == nil {
		refuse(w, http.StatusUnauthorized, "Nicht angemeldet.")
		return
	}
	reply(w, s.auth.devices(ses))
}

func (s *Server) deviceRemove(w http.ResponseWriter, r *http.Request) {
	ses := s.session(r)
	if ses == nil {
		refuse(w, http.StatusUnauthorized, "Nicht angemeldet.")
		return
	}
	if !s.auth.removeDevice(ses.Person, r.PathValue("id")) {
		refuse(w, http.StatusNotFound, "Dieses Gerät gibt es nicht.")
		return
	}
	s.drop()
	reply(w, map[string]bool{"ok": true})
}

func (s *Server) socket(w http.ResponseWriter, r *http.Request) {
	ses := s.session(r)
	if ses == nil {
		refuse(w, http.StatusUnauthorized, "Nicht angemeldet.")
		return
	}
	// Accept refuses other origins than the host asked for.
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	s.hub.serve(r.Context(), ws, ses.Person, ses.Hash)
}
