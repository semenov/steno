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
//	GET  /v1/status       is it there, is the model loaded
//	GET  /v1/stream       a WebSocket: audio in, the growing text out
//	POST /v1/transcribe   a whole file of any format → its text

const (
	fileMost     = 4 << 30       // bytes
	fileMostTime = 4 * time.Hour // its audio is held in memory, 115 MB an hour
	sessionsMost = 8             // of one app at a time
)

type server struct {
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
	return &server{apps: appList{filepath.Join(state, "apps.json")}, engine: e, recordings: filepath.Join(state, "recordings"),
		dir: filepath.Join(state, "tmp"), sessions: map[string]*liveSession{}}
}

func (sv *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", sv.withApp(func(w http.ResponseWriter, r *http.Request, app *appInfo) {
		answer(w, 200, map[string]any{"ok": true, "app": app.Name, "model": gigaModel, "engine": sv.engine.state()})
	}))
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
			answer(w, 401, apiError{"This key isn't known, or was revoked", "key"})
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

// ---- a stream ----

type streamHello struct {
	Session string   `json:"session"` // to go on with after a lost connection
	Terms   []any    `json:"terms"`   // "Tailscale" or {"write": "Claude", "heard": ["клод"]}
	Gate    *bool    `json:"gate"`    // false: everything goes to the model, a quiet room too
	GateDB  *float64 `json:"gate_db"`
}

type streamAnswer struct {
	Session string  `json:"session,omitempty"`
	Have    *int    `json:"have,omitempty"` // bytes of audio received so far
	Text    *string `json:"text,omitempty"` // all of it, from the start
	Final   bool    `json:"final,omitempty"`
	Error   string  `json:"error,omitempty"`
	Code    string  `json:"code,omitempty"`
}

func (sv *server) stream(w http.ResponseWriter, r *http.Request, app *appInfo) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	say := func(a streamAnswer) error {
		b, _ := json.Marshal(a)
		wctx, done := context.WithTimeout(ctx, 20*time.Second)
		defer done()
		return c.Write(wctx, websocket.MessageText, b)
	}
	refuse := func(why, code string) {
		say(streamAnswer{Error: why, Code: code})
		c.Close(websocket.StatusPolicyViolation, code)
	}

	hctx, hdone := context.WithTimeout(ctx, 10*time.Second)
	kind, b, err := c.Read(hctx)
	hdone()
	var hello streamHello
	if err != nil {
		return
	}
	if kind != websocket.MessageText || json.Unmarshal(b, &hello) != nil {
		refuse("The first message must be JSON", "bad_request")
		return
	}
	s, why, code := sv.session(app, hello)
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
		for {
			kind, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			select {
			case <-gone: // another connection feeds it now
				return
			default:
			}
			if kind == websocket.MessageBinary {
				s.add(b)
				continue
			}
			var m struct{ End, Drop bool }
			json.Unmarshal(b, &m)
			if m.Drop {
				sv.forget(s.id)
				s.drop("")
				c.Close(websocket.StatusNormalClosure, "dropped")
				return
			}
			if m.End {
				s.end()
			}
		}
	}()
	go func() { // notices a connection that died without a word
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pctx, done := context.WithTimeout(ctx, 15*time.Second)
				err := c.Ping(pctx)
				done()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	said := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-gone:
			refuse("Another connection took this session over", "taken")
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
			s.mu.Lock()
			t, fail := s.text, s.fail
			s.mu.Unlock()
			if fail != "" {
				code := "engine"
				if s.dropped {
					code = "dropped"
				}
				say(streamAnswer{Text: &t, Error: fail, Code: code})
			} else if say(streamAnswer{Text: &t, Final: true}) != nil {
				return // it may come back for it
			}
			c.Close(websocket.StatusNormalClosure, "")
			return
		}
	}
}

func (sv *server) session(app *appInfo, h streamHello) (s *liveSession, why, code string) {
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
	terms, err := readTerms(h.Terms)
	if err != nil {
		return nil, err.Error(), "bad_request"
	}
	gate := gateLevel
	if h.GateDB != nil && *h.GateDB < 0 {
		gate = *h.GateDB
	}
	if h.Gate != nil && !*h.Gate {
		gate = 0
	}
	s = &liveSession{newSession(app.Name, gate, terms), app.KeyHash}
	sv.sessions[s.id] = s
	go s.run(sv.engine, true, sv.keepDir(app))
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

func readTerms(list []any) (*termSet, error) {
	var terms []term
	for _, v := range list {
		if w, ok := v.(string); ok {
			terms = append(terms, term{Write: w})
			continue
		}
		var t term
		b, _ := json.Marshal(v)
		if json.Unmarshal(b, &t) != nil || t.Write == "" {
			return nil, errors.New(`A term is "word" or {"write": "word", "heard": ["..."]}`)
		}
		terms = append(terms, t)
	}
	return newTerms(terms), nil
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
	terms, err := readTerms(list)
	if err != nil {
		answer(w, 400, apiError{err.Error(), "bad_request"})
		return
	}
	pcm, err := sv.decode(r.Context(), http.MaxBytesReader(w, r.Body, fileMost))
	if err != nil {
		if r.Context().Err() == nil {
			answer(w, 400, apiError{err.Error(), "audio"})
		}
		return
	}
	s := newSession(app.Name, 0, terms)
	s.add(pcm)
	s.end()
	go s.run(sv.engine, false, sv.keepDir(app))
	select {
	case <-s.done:
	case <-r.Context().Done():
		s.drop("The app went away")
		return
	}
	if s.fail != "" {
		answer(w, 503, apiError{s.fail, "engine"})
		return
	}
	answer(w, 200, map[string]any{"text": s.text, "seconds": float64(len(pcm)) / bytesPerSec, "model": gigaModel})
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
		return nil, errors.New("ffmpeg isn't installed (brew install ffmpeg)")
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
		return nil, errors.New("The recording is longer than 4 hours")
	}
	if err != nil || len(pcm) == 0 {
		log.Printf("ffmpeg: %v %s", err, errs.String())
		return nil, errors.New("This isn't audio ffmpeg can read")
	}
	return pcm, nil
}
