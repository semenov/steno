package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"
)

// A session is one recording on its way to text, live or a whole file. It isn't tied to a
// connection: a phone that lost its own comes back to the session and goes on (server.go). It
// keeps all of its audio, so when the model's process fails, a new one hears it from the start.

const (
	sessionTTL  = 2 * time.Minute // without a connection
	sessionMost = 3600 * bytesPerSec
	attempts    = 2
)

type session struct {
	voice     *voiceKey
	finalText *string
	id, app   string
	gate      float64 // dB; 0: everything goes to the model
	started   time.Time

	more   chan struct{} // there's audio, or the end
	cancel chan struct{}
	done   chan struct{} // the final text, an error, or dropped

	mu      sync.Mutex
	pcm     []byte
	have    int // bytes that came
	text    string
	ended   bool
	dropped bool
	fail    string
	changed chan struct{} // of the connection it has now
	gone    chan struct{} // closed when another takes over
	left    time.Time     // when the last connection went
}

func newSession(app string, gate float64) *session {
	b := make([]byte, 16)
	rand.Read(b)
	return &session{id: hex.EncodeToString(b), app: app, gate: gate, started: time.Now(), left: time.Now(),
		more: make(chan struct{}, 1), cancel: make(chan struct{}), done: make(chan struct{})}
}

func nudge(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// add takes the next audio. At an hour the recording ends by itself, with its text.
func (s *session) add(pcm []byte) (have int) {
	s.mu.Lock()
	if !s.ended {
		s.pcm = append(s.pcm, pcm...)
		s.have = len(s.pcm)
		s.ended = (s.gate != 0 || s.voice != nil) && s.have >= sessionMost
	}
	have = s.have
	s.mu.Unlock()
	nudge(s.more)
	return
}

func (s *session) end() {
	s.mu.Lock()
	s.ended = true
	s.mu.Unlock()
	nudge(s.more)
}

func (s *session) drop(why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dropped {
		s.dropped, s.fail = true, why
		close(s.cancel)
	}
}

// attach gives the session to a connection, taking it from the one before.
func (s *session) attach() (changed, gone chan struct{}, have int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone != nil {
		close(s.gone)
	}
	s.changed, s.gone = make(chan struct{}, 1), make(chan struct{})
	nudge(s.changed) // what there is already
	return s.changed, s.gone, s.have
}

func (s *session) detach(gone chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone == gone {
		s.changed, s.gone, s.left = nil, nil, time.Now()
	}
}

func (s *session) expired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gone == nil && time.Since(s.left) > sessionTTL
}

// run takes the session to its end. live: the text is wanted as it grows. keep: the folder to
// write the recording down in, or "".
func (s *session) run(e *engine, live bool, keep string) {
	var err error
	for n := range attempts {
		if err = s.attempt(e, live, n); err == nil {
			break
		}
		log.Printf("%s: %v", s.app, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil && s.fail == "" {
		s.fail = "Recognition failed: " + err.Error()
	}
	sec := float64(len(s.pcm)) / bytesPerSec
	log.Printf("%s: %.1f s of audio, %d characters, %.1f s of work", s.app, sec, len([]rune(s.text)), time.Since(s.started).Seconds())
	if s.voice != nil {
		s.ended = true
		s.voice.finish(s)
	}
	if keep != "" && len(s.pcm) > 0 {
		if err := keepRecording(keep, s); err != nil {
			log.Printf("%s: not kept: %v", s.app, err)
		}
	}
	s.pcm = nil
	close(s.done)
}

func (s *session) attempt(e *engine, live bool, n int) error {
	var g *voiceGate
	if s.gate != 0 {
		g = newVoiceGate(s.gate)
	}
	at := 0
	next := func() ([]byte, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !live { // all of it is here
			from := at
			at = cutPiece(s.pcm[:len(s.pcm)&^1], from)
			return s.pcm[from:at], at >= len(s.pcm)&^1
		}
		pcm := s.pcm[:len(s.pcm)&^1]
		if g != nil {
			// First as if there was more to come: a recording that's all here already (read again
			// after a failure) has to give what it gave while it was spoken.
			out := append([]byte(nil), g.pass(pcm, false)...)
			if s.ended {
				out = append(out, g.pass(pcm, true)...)
			}
			return out, s.ended
		}
		out := pcm[at:]
		at = len(pcm)
		return out, s.ended
	}
	var raw strings.Builder
	return e.read(fmt.Sprintf("%s-%d", s.id, n), !live, next, s.more, s.cancel, func(text string, done bool) {
		raw.WriteString(text)
		if !live && !done {
			return
		}
		t := strings.TrimSpace(raw.String())
		s.mu.Lock()
		defer s.mu.Unlock()
		// After a failure the text shown stays until the new process has caught up with it.
		if n == 0 || done || len(t) >= len(s.text) {
			s.text = t
		}
		if s.changed != nil {
			nudge(s.changed)
		}
	})
}

// A file is read in pieces of up to wholeMost, cut where it's quietest. Longer ones would hold a
// stream's words back more: the model does one thing at a time.
const (
	wholeMost  = 20 * bytesPerSec
	wholeLeast = 10 * bytesPerSec
)

// cutPiece gives where the piece that starts at from ends.
func cutPiece(pcm []byte, from int) int {
	if len(pcm)-from <= wholeMost {
		return len(pcm)
	}
	const win = bytesPerSec * 3 / 10
	best, bestAt := math.Inf(1), 0
	for at := from + wholeLeast; at+win <= from+wholeMost; at += bytesPerSec / 20 {
		if l := loudness(pcm[at : at+win]); l < best {
			best, bestAt = l, at+win/2
		}
	}
	return bestAt &^ 1
}
