package approval

import (
	"crypto/rand"
	"log"
	"sync"
	"time"
)

const (
	wait    = 2 * time.Minute // so long the person has for the click
	maxOpen = 5               // questions at once per person
)

// Question on a person's pages, or the end of one (Done).
type Question struct {
	ID     string `json:"id"`
	Person string `json:"person"`
	Title  string `json:"title,omitempty"`
	Lines  []Line `json:"lines,omitempty"`
	Done   bool   `json:"done,omitempty"`
}

// Answers for the model.
const (
	declined = "Not done: the user declined this on their page. Do not try it again or in another way; ask what they want instead."
	noAnswer = "Not done: the user did not confirm this on their page within two minutes. Tell them; try again only when they ask for it."
	noPage   = "Not done: this needs the user's click on the assistant's page in the browser, and none is open."
	stopped  = "Not done: the user stopped."
	tooMany  = "Not done: too many questions are open on the user's page already."
)

type pending struct {
	q      Question
	answer chan bool
}

// Service asks for the clicks. Set the fields before the first Ask.
type Service struct {
	Rules Rules
	Emit  func(Question)           // to the person's pages
	Open  func(person string) bool // whether one is open
	Wait  time.Duration            // 0: two minutes

	mu   sync.Mutex
	open []*pending
}

// Ask waits for the person's click where the call needs one: "" = go ahead, otherwise what the
// model is told. stop ends the waiting (the answer was stopped).
func (s *Service) Ask(name string, args map[string]any, person string, stop <-chan struct{}) string {
	if !s.Rules.Needed(name, args, person) {
		return ""
	}
	if person == "" || !s.Open(person) {
		log.Printf("[Approval] %s: no page open, not done", name)
		return noPage
	}
	p := &pending{q: Question{ID: rand.Text(), Person: person}, answer: make(chan bool, 1)}
	p.q.Title, p.q.Lines = s.Rules.Describe(name, args)
	s.mu.Lock()
	n := 0
	for _, o := range s.open {
		if o.q.Person == person {
			n++
		}
	}
	if n >= maxOpen {
		s.mu.Unlock()
		return tooMany
	}
	s.open = append(s.open, p)
	s.mu.Unlock()
	s.Emit(p.q)
	limit := s.Wait
	if limit == 0 {
		limit = wait
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	out := ""
	select {
	case yes := <-p.answer:
		if !yes {
			out = declined
		}
	case <-timer.C:
		out = noAnswer
	case <-stop:
		out = stopped
	}
	if s.take(p.q.ID, person) == nil && (out == noAnswer || out == stopped) {
		log.Printf("[Approval] %s: the click came too late", name)
	}
	select {
	case <-stop: // clicked and stopped at once: stopped counts
		out = stopped
	default:
	}
	s.Emit(Question{ID: p.q.ID, Person: person, Done: true})
	if out == "" {
		log.Printf("[Approval] %s: confirmed by %s", name, person)
	} else {
		log.Printf("[Approval] %s: %s", name, out)
	}
	return out
}

// take removes an open question of person; nil when there is none.
func (s *Service) take(id, person string) *pending {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, p := range s.open {
		if p.q.ID == id && p.q.Person == person {
			s.open = append(s.open[:i:i], s.open[i+1:]...)
			return p
		}
	}
	return nil
}

// Answer: the person's click. A question of somebody else, or one that is over, stays as it is.
func (s *Service) Answer(id, person string, yes bool) {
	if p := s.take(id, person); p != nil {
		p.answer <- yes
	}
}

// Repeat sends the open questions of person again: a page has just opened.
func (s *Service) Repeat(person string) {
	s.mu.Lock()
	var list []Question
	for _, p := range s.open {
		if p.q.Person == person {
			list = append(list, p.q)
		}
	}
	s.mu.Unlock()
	for _, q := range list {
		s.Emit(q)
	}
}
