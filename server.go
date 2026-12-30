package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// What apps talk to, on 127.0.0.1 only; docs/protocol.md has it for whoever writes a client.
//
//	GET  /v1/version      which steno this is; needs no key
//	GET  /v1/status       is it there, is the model loaded
//	GET  /v1/stream       a WebSocket: audio in, the growing text out
//	POST /v1/transcribe   a whole file of any format → its text

const (
	fileMost     = 4 << 30       // bytes
	fileMostTime = 4 * time.Hour // its audio is held in memory, 115 MB an hour
	sessionsMost = 8             // of one app at a time
)

type server struct {
	voice      voiceKey
	apps       appList
	engine     *engine
	recordings string
	dir        string // for files being decoded

	mu       sync.Mutex
	sessions map[string]*liveSession
}

type liveSession struct {
	*session
	keyHash string
}

const unknownKey = "This key isn't known, or was revoked"

type apiError struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func newServer(state string, e *engine) *server {
	return &server{voice: voiceKey{dir: filepath.Join(state, "voicekey"), slot: make(chan struct{}, 1)}, apps: appList{filepath.Join(state, "apps.json")}, engine: e, recordings: filepath.Join(state, "recordings"),
		dir: filepath.Join(state, "tmp"), sessions: map[string]*liveSession{}}
}

func (sv *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", sv.withApp(func(w http.ResponseWriter, r *http.Request, app *appInfo) {
		answer(w, 200, map[string]any{"ok": true, "app": app.Name, "model": gigaModel, "engine": sv.engine.state(), "version": version})
	}))
	mux.HandleFunc("GET /v1/version", func(w http.ResponseWriter, r *http.Request) { // for `steno status`, without a key
		answer(w, 200, map[string]string{"steno": version})
	})
	mux.HandleFunc("GET /v1/stream", sv.withApp(sv.stream))
	mux.HandleFunc("POST /v1/transcribe", sv.withApp(sv.transcribe))
	return mux
}

// withApp lets in who has a key. A page in a browser could reach 127.0.0.1 too, but not without one.
func (sv *server) withApp(f func(http.ResponseWriter, *http.Request, *appInfo)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		app := sv.apps.byHash(keyHash(strings.TrimSpace(key)))
		if app == nil {
			answer(w, 401, apiError{unknownKey, "key"})
			return
		}
		f(w, r, app)
	}
}

func (sv *server) keepDir(app *appInfo) string {
	if app.Keep {
		return sv.recordings
	}
	return ""
}

// tidy ends sessions nobody came back to and those of revoked apps.
func (sv *server) tidy(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sv.tidyOnce()
		}
	}
}

// close ends what's going on, so that recordings to be kept are, and then the model.
func (sv *server) close() {
	sv.mu.Lock()
	all := sv.sessions
	sv.sessions = map[string]*liveSession{}
	sv.mu.Unlock()
	for _, s := range all {
		s.drop("steno was stopped")
	}
	late := time.After(3 * time.Second)
	for _, s := range all {
		select {
		case <-s.done:
		case <-late:
		}
	}
	sv.engine.close()
	sv.voice.close()
}

func (sv *server) tidyOnce() {
	apps, err := sv.apps.all()
	sv.mu.Lock()
	defer sv.mu.Unlock()
	for id, s := range sv.sessions {
		known := err != nil // a file that can't be read now revokes nobody
		for _, a := range apps {
			known = known || a.KeyHash == s.keyHash
		}
		if !known {
			s.drop("This key was revoked")
		} else if s.expired() {
			s.drop("The connection was lost")
		} else {
			continue
		}
		delete(sv.sessions, id)
	}
}

// ---- the conversation, over a local WebSocket or through the relay (tunnel.go) ----

// A wire carries messages both ways, in order.
type wire interface {
	read(ctx context.Context) (binary bool, b []byte, err error)
	write(ctx context.Context, b []byte) error
	ping(ctx context.Context) error
	close(code string)
}

type localWire struct{ c *websocket.Conn }

func (l localWire) read(ctx context.Context) (bool, []byte, error) {
	kind, b, err := l.c.Read(ctx)
	return kind == websocket.MessageBinary, b, err
}
func (l localWire) write(ctx context.Context, b []byte) error {
	return l.c.Write(ctx, websocket.MessageText, b)
}
func (l localWire) ping(ctx context.Context) error { return l.c.Ping(ctx) }
func (l localWire) close(code string)              { l.c.Close(websocket.StatusNormalClosure, code) }

type hello struct {
	Key     string   `json:"key"`     // through the relay; a local app has it in its request
	Status  bool     `json:"status"`  // only asks
	File    bool     `json:"file"`    // a whole file comes, of any format
	Session string   `json:"session"` // to go on with after a lost connection
	Terms   []any    `json:"terms"`   // "Tailscale" or {"write": "Claude", "heard": ["клод"]}
	Gate    *bool    `json:"gate"`    // false: everything goes to the model, a quiet room too
	GateDB  *float64 `json:"gate_db"`
}

type streamAnswer struct {
	Session string  `json:"session,omitempty"`
	Have    *int    `json:"have,omitempty"` // bytes received so far
	Text    *string `json:"text,omitempty"` // all of it, from the start
	Final   bool    `json:"final,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
	Engine  string  `json:"engine,omitempty"`
	Error   string  `json:"error,omitempty"`
	Code    string  `json:"code,omitempty"`
}

const (
	messageMost = 1 << 20
	haveEvery   = 256 << 10 // how often steno says what it has; an app stays 1 MB ahead of it at most
)

func (sv *server) stream(w http.ResponseWriter, r *http.Request, app *appInfo) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(messageMost)
	sv.talk(r.Context(), localWire{c}, app)
}

// talk has one conversation: a stream, a file or a question. app is nil when it still has to show
// its key, in the first message.
func (sv *server) talk(ctx context.Context, c wire, app *appInfo) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	say := func(a streamAnswer) error {
		b, _ := json.Marshal(a)
		wctx, done := context.WithTimeout(ctx, 20*time.Second)
		defer done()
		return c.write(wctx, b)
	}
	refuse := func(why, code string) {
		say(streamAnswer{Error: why, Code: code})
		c.close(code)
	}

	hctx, hdone := context.WithTimeout(ctx, 10*time.Second)
	binary, b, err := c.read(hctx)
	hdone()
	if err != nil {
		return
	}
	var h hello
	if binary || json.Unmarshal(b, &h) != nil {
		refuse("The first message must be JSON", "bad_request")
		return
	}
	if app == nil {
		if app = sv.apps.byHash(keyHash(h.Key)); app == nil {
			refuse(unknownKey, "key")
			return
		}
	}
	if h.Status {
		say(streamAnswer{Engine: sv.engine.state()})
		c.close("")
		return
	}
	go func() { // notices a connection that died without a word
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pctx, done := context.WithTimeout(ctx, 15*time.Second)
				err := c.ping(pctx)
				done()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	if h.File {
		sv.takeFile(ctx, cancel, c, app, h, say, refuse)
		return
	}

	s, why, code := sv.session(app, h)
	if s == nil {
		refuse(why, code)
		return
	}
	changed, gone, have := s.attach()
	defer s.detach(gone)
	if say(streamAnswer{Session: s.id, Have: &have}) != nil {
		return
	}
	go func() {
		defer cancel()
		told := have
		for {
			binary, b, err := c.read(ctx)
			if err != nil {
				return
			}
			select {
			case <-gone: // another connection feeds it now
				return
			default:
			}
			if binary {
				if have := s.add(b); have-told >= haveEvery {
					told = have
					say(streamAnswer{Have: &have})
				}
				continue
			}
			var m struct{ End, Drop bool }
			json.Unmarshal(b, &m)
			if m.Drop {
				sv.forget(s.id)
				s.drop("")
				c.close("dropped")
				return
			}
			if m.End {
				s.end()
			}
		}
	}()

	said := ""
	for {
		select {
		case <-gone:
			refuse("Another connection took this session over", "taken")
			return
		case <-ctx.Done():
			return
		case <-changed:
			s.mu.Lock()
			t := s.text
			s.mu.Unlock()
			if t != said {
				said = t
				if say(streamAnswer{Text: &t}) != nil {
					return
				}
			}
		case <-s.done:
			a := s.outcome()
			if say(a) == nil { // else it may come back for it
				c.close(a.Code)
			}
			return
		}
	}
}

// outcome is what a session that's over came to.
func (s *session) outcome() streamAnswer {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.text
	if s.finalText != nil {
		t = *s.finalText
	}
	a := streamAnswer{Text: &t, Seconds: float64(s.have) / bytesPerSec, Error: s.fail, Final: s.fail == ""}
	if s.dropped {
		a.Code = "dropped"
	} else if s.fail != "" {
		a.Code = "engine"
	}
	return a
}

// takeFile: the file comes in binary messages, then {"end": true}. A lost connection ends it.
func (sv *server) takeFile(ctx context.Context, cancel func(), c wire, app *appInfo, h hello,
	say func(streamAnswer) error, refuse func(why, code string)) {
	if err := validateTerms(h.Terms); err != nil {
		refuse(err.Error(), "bad_request")
		return
	}
	zero := 0
	if say(streamAnswer{Have: &zero}) != nil {
		return
	}
	pr, pw := io.Pipe()
	defer pr.Close() // nobody reads any more: the writer below stops
	go func() {
		defer cancel()
		have, told := 0, 0
		for {
			binary, b, err := c.read(ctx)
			if err != nil {
				pw.CloseWithError(errors.New("The connection was lost"))
				return
			}
			if binary {
				if have += len(b); have > fileMost {
					pw.CloseWithError(errors.New("The file is larger than 4 GB"))
				}
				pw.Write(b)
				if have-told >= haveEvery {
					told = have
					say(streamAnswer{Have: &told})
				}
				continue
			}
			var m struct{ End, Drop bool }
			json.Unmarshal(b, &m)
			if m.Drop {
				return
			}
			if m.End {
				pw.Close()
			}
		}
	}()
	s, err := sv.readFile(ctx, pr, app)
	if err != nil {
		refuse(err.Error(), "audio")
		return
	}
	if s == nil {
		return
	}
	a := s.outcome()
	say(a)
	c.close(a.Code)
}

func (sv *server) session(app *appInfo, h hello) (s *liveSession, why, code string) {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	if h.Session != "" {
		s = sv.sessions[h.Session]
		if s == nil || s.keyHash != app.KeyHash {
			return nil, "This recording has ended", "gone"
		}
		return s, "", ""
	}
	n := 0
	for _, o := range sv.sessions {
		if o.keyHash == app.KeyHash && !o.over() {
			n++
		}
	}
	if n >= sessionsMost {
		return nil, "Too many recordings at once", "busy"
	}
	if err := validateTerms(h.Terms); err != nil {
		return nil, err.Error(), "bad_request"
	}
	gate := gateLevel
	if h.GateDB != nil && *h.GateDB < 0 {
		gate = *h.GateDB
	}
	if h.Gate != nil && !*h.Gate {
		gate = 0
	}
	s = &liveSession{newSession(app.Name, gate), app.KeyHash}
	sv.sessions[s.id] = s
	sv.startSession(s.session, app, true)
	return s, "", ""
}

func (s *session) over() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (sv *server) forget(id string) {
	sv.mu.Lock()
	delete(sv.sessions, id)
	sv.mu.Unlock()
}

// Validate legacy hints for protocol compatibility. Never apply them to the transcript.
func validateTerms(list []any) error {
	for _, v := range list {
		if _, ok := v.(string); ok {
			continue
		}
		var t struct {
			Write string
			Heard []string
		}
		b, _ := json.Marshal(v)
		if json.Unmarshal(b, &t) != nil || t.Write == "" {
			return errors.New(`A term is "word" or {"write": "word", "heard": ["..."]}`)
		}
	}
	return nil
}

// ---- a whole file ----

func (sv *server) transcribe(w http.ResponseWriter, r *http.Request, app *appInfo) {
	var list []any
	if q := r.Header.Get("Steno-Terms"); q != "" {
		if json.Unmarshal([]byte(q), &list) != nil {
			answer(w, 400, apiError{"Steno-Terms must be a JSON list", "bad_request"})
			return
		}
	}
	if err := validateTerms(list); err != nil {
		answer(w, 400, apiError{err.Error(), "bad_request"})
		return
	}
	s, err := sv.readFile(r.Context(), http.MaxBytesReader(w, r.Body, fileMost), app)
	if err != nil {
		answer(w, 400, apiError{err.Error(), "audio"})
	} else if s == nil {
		return
	} else if a := s.outcome(); a.Error != "" {
		answer(w, 503, apiError{a.Error, a.Code})
	} else {
		answer(w, 200, map[string]any{"text": *a.Text, "seconds": a.Seconds, "model": gigaModel})
	}
}

// readFile gives the finished session of a file; nil: the app went away.
func (sv *server) readFile(ctx context.Context, body io.Reader, app *appInfo) (*session, error) {
	pcm, err := sv.decode(ctx, body)
	if ctx.Err() != nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := newSession(app.Name, 0)
	s.add(pcm)
	s.end()
	sv.startSession(s, app, false)
	select {
	case <-s.done:
		return s, nil
	case <-ctx.Done():
		s.drop("The app went away")
		return nil, nil
	}
}

// decode turns a file of any format into what the model hears. ffmpeg needs a real file: an .m4a
// has its index at the end.
func (sv *server) decode(ctx context.Context, body io.Reader) ([]byte, error) {
	if err := os.MkdirAll(sv.dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(sv.dir, "file-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, body)
	f.Close()
	if err != nil {
		return nil, errors.New("The file didn't come whole: " + err.Error())
	}
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return decodeWithMac(ctx, f.Name())
	}
	cmd := exec.CommandContext(ctx, bin, "-nostdin", "-v", "error", "-protocol_whitelist", "file", "-i", f.Name(),
		"-vn", "-ac", "1", "-ar", "16000", "-f", "s16le", "pipe:1")
	var errs strings.Builder
	cmd.Stderr = &errs
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	most := int64(fileMostTime.Seconds()) * bytesPerSec
	pcm, _ := io.ReadAll(io.LimitReader(out, most+1))
	long := int64(len(pcm)) > most
	if long {
		cmd.Process.Kill()
	}
	err = cmd.Wait()
	if long {
		return nil, errTooLong
	}
	if err != nil || len(pcm) == 0 {
		log.Printf("ffmpeg: %v %s", err, errs.String())
		return nil, errors.New("This isn't audio ffmpeg can read")
	}
	return pcm, nil
}
