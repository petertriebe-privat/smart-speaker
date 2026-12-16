package webgate

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"echo-assistant/internal/store"
)

// Signing in: with a passkey only. A new device is let in with a code the assistant sends to the
// owner's messenger; the code works only in the browser that asked for it. There is no password
// and no other way in.

const (
	authFile      = "webgate.json"
	flowTTL       = 10 * time.Minute // a code, or a sign-in under way
	codeTries     = 5
	codeEvery     = 30 * time.Second // between two codes, whoever asks
	codesPerHour  = 5
	maxFlows      = 500 // sign-ins under way; more are refused (nobody has that many)
	sessionIdle   = 30 * 24 * time.Hour
	sessionMax    = 180 * 24 * time.Hour
	sessionTouch  = time.Hour // how exactly Seen is kept (each change is a write)
	maxSessions   = 50
	maxDeviceName = 80
)

// device: a passkey.
type device struct {
	Name    string              `json:"name"`
	Created time.Time           `json:"created"`
	Used    time.Time           `json:"used"`
	Key     webauthn.Credential `json:"key"`
}

func (d *device) id() string { return base64.RawURLEncoding.EncodeToString(d.Key.ID) }

// user: a person of the household with passkeys; the passkeys carry Handle.
type user struct {
	Person  string    `json:"person"` // people id
	Name    string    `json:"name"`
	Handle  []byte    `json:"handle"`
	Devices []*device `json:"devices"`
}

func (u *user) WebAuthnID() []byte          { return u.Handle }
func (u *user) WebAuthnName() string        { return u.Name }
func (u *user) WebAuthnDisplayName() string { return u.Name }
func (u *user) WebAuthnCredentials() []webauthn.Credential {
	var out []webauthn.Credential
	for _, d := range u.Devices {
		out = append(out, d.Key)
	}
	return out
}

// session: a browser that is signed in. Only the cookie's hash is kept.
type session struct {
	Hash    string    `json:"hash"`
	Person  string    `json:"person"`
	Device  string    `json:"device"` // the passkey's id
	Created time.Time `json:"created"`
	Seen    time.Time `json:"seen"`
}

// flow: a sign-in or an enrolment under way, tied to the browser by a cookie.
type flow struct {
	expires  time.Time
	enrol    bool
	code     string
	tries    int
	verified bool // the code was right
	person   string
	name     string
	data     *webauthn.SessionData
}

type auth struct {
	wa *webauthn.WebAuthn

	mu       sync.Mutex
	users    []*user
	sessions []*session
	flows    map[string]*flow // by the cookie's hash
	codes    []time.Time      // when codes went out, the last hour
	now      func() time.Time
}

// newAuth: origin is the page's address ("https://assistant.example.org").
func newAuth(origin, name string) (*auth, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("origin %q is not an address", origin)
	}
	wa, err := webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: name, RPOrigins: []string{origin},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, UserVerification: protocol.VerificationRequired},
		AttestationPreference: protocol.PreferNoAttestation})
	if err != nil {
		return nil, err
	}
	a := &auth{wa: wa, flows: map[string]*flow{}, now: time.Now}
	var kept struct {
		Users    []*user    `json:"users"`
		Sessions []*session `json:"sessions"`
	}
	if store.Exists(authFile) && !store.LoadJSON(authFile, &kept) {
		return nil, errors.New(authFile + " is not readable") // never start over with nobody signed up
	}
	a.users, a.sessions = kept.Users, kept.Sessions
	return a, nil
}

func (a *auth) saveLocked() error {
	err := store.SaveJSON(authFile, map[string]any{"users": a.users, "sessions": a.sessions})
	if err != nil {
		log.Printf("[Gate] %v", err)
	}
	return err
}

func hashOf(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails (crypto/rand)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (a *auth) userLocked(person string) *user {
	for _, u := range a.users {
		if u.Person == person {
			return u
		}
	}
	return nil
}

// addFlowLocked keeps a flow and returns its cookie.
func (a *auth) addFlowLocked(f *flow) (string, error) {
	now := a.now()
	for k, old := range a.flows {
		if now.After(old.expires) {
			delete(a.flows, k)
		}
	}
	if len(a.flows) >= maxFlows {
		return "", errBusy
	}
	f.expires = now.Add(flowTTL)
	token := newToken()
	a.flows[hashOf(token)] = f
	return token, nil
}

func (a *auth) flowLocked(token string) *flow {
	f := a.flows[hashOf(token)]
	if f == nil || a.now().After(f.expires) {
		return nil
	}
	return f
}

// Errors for the user.
var (
	errBusy    = errors.New("Gerade zu viele Anmeldungen. Bitte in ein paar Minuten noch einmal.")
	errExpired = errors.New("Das hat zu lange gedauert. Bitte von vorn beginnen.")
	errCode    = errors.New("Der Code stimmt nicht.")
	errTries   = errors.New("Zu viele falsche Versuche. Bitte einen neuen Code anfordern.")
	errPasskey = errors.New("Der Passkey wurde nicht angenommen.")
)

// newCode starts an enrolment for person and returns the code to send and the browser's cookie.
func (a *auth) newCode(person, name string) (code, token string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.codes = slices.DeleteFunc(a.codes, func(t time.Time) bool { return now.Sub(t) > time.Hour })
	if n := len(a.codes); n >= codesPerHour || n > 0 && now.Sub(a.codes[n-1]) < codeEvery {
		return "", "", errBusy
	}
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		return "", "", err
	}
	code = fmt.Sprintf("%08d", n)
	token, err = a.addFlowLocked(&flow{enrol: true, code: code, person: person, name: name})
	if err != nil {
		return "", "", err
	}
	a.codes = append(a.codes, now)
	return code, token, nil
}

// beginEnrol checks the code and returns the options for a new passkey.
func (a *auth) beginEnrol(token, code string) (*protocol.CredentialCreation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f := a.flowLocked(token)
	if f == nil || !f.enrol {
		return nil, errExpired
	}
	if f.tries++; f.tries > codeTries {
		delete(a.flows, hashOf(token))
		return nil, errTries
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(f.code)) != 1 {
		return nil, errCode
	}
	u := a.userLocked(f.person)
	if u == nil {
		// Kept only once the passkey exists (finishEnrol).
		handle := make([]byte, 32)
		rand.Read(handle)
		u = &user{Person: f.person, Name: f.name, Handle: handle}
	}
	var known []protocol.CredentialDescriptor
	for _, c := range u.WebAuthnCredentials() {
		known = append(known, c.Descriptor())
	}
	options, data, err := a.wa.BeginRegistration(u, webauthn.WithExclusions(known))
	if err != nil {
		return nil, err
	}
	f.verified, f.data = true, data
	return options, nil
}

// finishEnrol keeps the new passkey and signs the browser in.
func (a *auth) finishEnrol(token, deviceName string, response []byte) (sessionToken string, err error) {
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return "", errPasskey
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f := a.flowLocked(token)
	if f == nil || !f.enrol || !f.verified || f.data == nil {
		return "", errExpired
	}
	delete(a.flows, hashOf(token)) // one try
	u := a.userLocked(f.person)
	isNew := u == nil
	if isNew {
		u = &user{Person: f.person, Name: f.name, Handle: f.data.UserID}
	}
	key, err := a.wa.CreateCredential(u, *f.data, parsed)
	if err != nil {
		log.Printf("[Gate] new passkey refused: %v", err)
		return "", errPasskey
	}
	if r := []rune(deviceName); len(r) > maxDeviceName {
		deviceName = string(r[:maxDeviceName])
	}
	d := &device{Name: deviceName, Created: a.now(), Used: a.now(), Key: *key}
	u.Devices = append(u.Devices, d)
	if isNew {
		a.users = append(a.users, u)
	}
	log.Printf("[Gate] new passkey for %s: %s", u.Person, d.Name)
	return a.openLocked(u, d)
}

// beginLogin: any passkey of this page; the browser offers the ones it has.
func (a *auth) beginLogin() (*protocol.CredentialAssertion, string, error) {
	options, data, err := a.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	token, err := a.addFlowLocked(&flow{data: data})
	return options, token, err
}

func (a *auth) finishLogin(token string, response []byte) (sessionToken string, err error) {
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return "", errPasskey
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f := a.flowLocked(token)
	if f == nil || f.enrol {
		return "", errExpired
	}
	delete(a.flows, hashOf(token))
	var u *user
	_, key, err := a.wa.ValidatePasskeyLogin(func(_, handle []byte) (webauthn.User, error) {
		for _, have := range a.users {
			if len(handle) > 0 && subtle.ConstantTimeCompare(have.Handle, handle) == 1 {
				u = have
				return have, nil
			}
		}
		return nil, errors.New("unknown user handle")
	}, *f.data, parsed)
	if err != nil {
		log.Printf("[Gate] sign-in refused: %v", err)
		return "", errPasskey
	}
	if key.Authenticator.CloneWarning {
		log.Printf("[Gate] sign-in refused: the passkey's counter went back, it may have been copied")
		return "", errPasskey
	}
	for _, d := range u.Devices {
		if slices.Equal(d.Key.ID, key.ID) {
			d.Key, d.Used = *key, a.now()
			return a.openLocked(u, d)
		}
	}
	return "", errPasskey
}

// openLocked starts a session.
func (a *auth) openLocked(u *user, d *device) (string, error) {
	now := a.now()
	a.sessions = slices.DeleteFunc(a.sessions, func(s *session) bool { return s.over(now) })
	if len(a.sessions) >= maxSessions {
		oldest := slices.MinFunc(a.sessions, func(x, y *session) int { return x.Seen.Compare(y.Seen) })
		a.sessions = slices.DeleteFunc(a.sessions, func(s *session) bool { return s == oldest })
	}
	token := newToken()
	a.sessions = append(a.sessions, &session{Hash: hashOf(token), Person: u.Person, Device: d.id(), Created: now, Seen: now})
	if err := a.saveLocked(); err != nil {
		return "", errors.New("Die Anmeldung konnte nicht gespeichert werden.")
	}
	return token, nil
}

func (s *session) over(now time.Time) bool {
	return now.Sub(s.Seen) > sessionIdle || now.Sub(s.Created) > sessionMax
}

// check: the session of a cookie, nil without a valid one.
func (a *auth) check(token string) *session {
	if token == "" {
		return nil
	}
	return a.checkHash(hashOf(token))
}

func (a *auth) checkHash(hash string) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	for _, s := range a.sessions {
		if s.Hash != hash {
			continue
		}
		if s.over(now) {
			return nil
		}
		if now.Sub(s.Seen) > sessionTouch {
			s.Seen = now
			a.saveLocked()
		}
		c := *s
		return &c
	}
	return nil
}

func (a *auth) close(hash string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessions = slices.DeleteFunc(a.sessions, func(s *session) bool { return s.Hash == hash })
	a.saveLocked()
}

// deviceInfo: a passkey for the page.
type deviceInfo struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	Used    time.Time `json:"used"`
	Current bool      `json:"current,omitempty"`
}

func (a *auth) devices(s *session) []deviceInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	list := []deviceInfo{}
	if u := a.userLocked(s.Person); u != nil {
		for _, d := range u.Devices {
			list = append(list, deviceInfo{d.id(), d.Name, d.Created, d.Used, d.id() == s.Device})
		}
	}
	return list
}

// removeDevice takes a passkey and its sessions away.
func (a *auth) removeDevice(person, id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	u := a.userLocked(person)
	if u == nil {
		return false
	}
	n := len(u.Devices)
	u.Devices = slices.DeleteFunc(u.Devices, func(d *device) bool { return d.id() == id })
	if len(u.Devices) == n {
		return false
	}
	a.sessions = slices.DeleteFunc(a.sessions, func(s *session) bool { return s.Person == person && s.Device == id })
	log.Printf("[Gate] a passkey of %s was removed", person)
	return a.saveLocked() == nil
}
