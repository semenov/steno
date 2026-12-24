package main

import (
	"bufio"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// Sber's GigaAM v4 on this Mac (docs/recognition.md). It's in PyTorch, so a Python process holds
// it (giga.py), ~2 GB, one for all apps: started by the first recording, ended after idle hours.

//go:embed giga.py
var gigaScript string

const (
	gigaModel     = "GigaAM-v4-rnnt"
	gigaIdle      = 3 * time.Hour
	gigaLoadLimit = 60 * time.Second // it takes 4 s
	gigaStall     = 15 * time.Second // a piece takes some 0.1 s
)

type gigaMsg struct {
	Ready bool   `json:"ready"`
	ID    string `json:"id"`
	Text  string `json:"text"`
	Done  bool   `json:"done"`
	Error string `json:"error"`
}

type engine struct {
	python, models string // read only: they may be another project's (place.go)
	dir            string // ours: the script and the log
	stall, idle    time.Duration

	mu     sync.Mutex
	now    *gigaProc
	closed bool
}

type gigaProc struct {
	cmd   *exec.Cmd
	stall time.Duration
	ready chan struct{}
	dead  chan struct{}

	wmu sync.Mutex // one line at a time
	in  io.WriteCloser

	mu    sync.Mutex
	subs  map[string]chan gigaMsg
	owed  int       // answers it still has to give
	moved time.Time // when it last answered, or was asked after a rest
}

// get gives the running process or starts one.
func (e *engine) get() (*gigaProc, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, errors.New("steno is stopping")
	}
	if e.now != nil && !e.now.ended() {
		return e.now, nil
	}
	if _, err := os.Stat(e.python); err != nil {
		return nil, fmt.Errorf("GigaAM isn't installed (steno setup): %w", err)
	}
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		return nil, err
	}
	script := filepath.Join(e.dir, "giga.py")
	if err := os.WriteFile(script, []byte(gigaScript), 0o600); err != nil {
		return nil, err
	}
	// -B: no compiled files written beside the libraries.
	cmd := exec.Command(e.python, "-I", "-B", "-u", script, e.models)
	cmd.Dir = e.dir
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	errs, err := os.Create(filepath.Join(e.dir, "giga.log"))
	if err != nil {
		return nil, err
	}
	defer errs.Close()
	cmd.Stderr = errs
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &gigaProc{cmd: cmd, stall: e.stall, in: in, ready: make(chan struct{}), dead: make(chan struct{}),
		subs: map[string]chan gigaMsg{}, moved: time.Now()}
	e.now = p
	go p.read(out)
	go e.watch(p)
	return p, nil
}

// state is for /v1/status.
func (e *engine) state() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.now == nil || e.now.ended() {
		return "asleep"
	}
	select {
	case <-e.now.ready:
		return "ready"
	default:
		return "loading"
	}
}

func (e *engine) close() {
	e.mu.Lock()
	p := e.now
	e.now, e.closed = nil, true
	e.mu.Unlock()
	if p != nil {
		p.in.Close()
		select {
		case <-p.dead:
		case <-time.After(3 * time.Second):
			p.cmd.Process.Kill()
			<-p.dead
		}
	}
}

func (p *gigaProc) ended() bool {
	select {
	case <-p.dead:
		return true
	default:
		return false
	}
}

func (p *gigaProc) read(out io.Reader) {
	t0 := time.Now()
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var m gigaMsg
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Ready {
			log.Printf("GigaAM loaded in %.1f s (pid %d)", time.Since(t0).Seconds(), p.cmd.Process.Pid)
		}
		p.mu.Lock()
		p.moved = time.Now()
		if m.Ready {
			close(p.ready)
		} else {
			p.owed--
		}
		ch := p.subs[m.ID]
		p.mu.Unlock()
		if ch != nil {
			ch <- m // never blocks: it holds more than a session may have on the way
		}
	}
	err := p.cmd.Wait()
	close(p.dead)
	log.Printf("GigaAM ended (%v)", err)
}

// watch kills a process that's stuck, and ends one nobody needed for hours.
func (e *engine) watch(p *gigaProc) {
	t := time.NewTicker(min(time.Second, p.stall/4))
	defer t.Stop()
	for {
		select {
		case <-p.dead:
			return
		case <-t.C:
		}
		e.mu.Lock()
		p.mu.Lock()
		still, limit := time.Since(p.moved), p.stall
		select {
		case <-p.ready:
		default:
			limit = gigaLoadLimit
		}
		stuck := p.owed > 0 && still > limit
		idle := len(p.subs) == 0 && e.idle > 0 && still > e.idle
		p.mu.Unlock()
		if (stuck || idle) && e.now == p {
			e.now = nil
		}
		e.mu.Unlock()
		if stuck {
			log.Printf("GigaAM gave no answer for %s, killing it", still.Round(time.Second))
			p.cmd.Process.Kill()
			return
		}
		if idle {
			p.in.Close() // it ends by itself
			return
		}
	}
}

func (p *gigaProc) send(v map[string]any, answered bool) error {
	b, _ := json.Marshal(v)
	p.mu.Lock()
	if answered {
		if p.owed == 0 {
			p.moved = time.Now()
		}
		p.owed++
	}
	p.mu.Unlock()
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err := p.in.Write(append(b, '\n'))
	return err
}

const (
	pieceMost = 2 * bytesPerSec // one message, when there's a backlog
	// A recording has so many messages at the model at most: one that catches up (after a cold
	// start) holds the others back by some 0.15 s only. A file has one, its pieces are longer.
	piecesAhead = 2
)

// read runs one recording through the model: next gives the audio there is now (nil: none yet),
// and whether that's the end; with whole, a file, it's one piece to be read on its own. more is signalled when there may be more; heard gets each new text.
func (e *engine) read(id string, whole bool, next func() ([]byte, bool), more <-chan struct{}, cancel <-chan struct{},
	heard func(text string, done bool)) error {
	p, err := e.get()
	if err != nil {
		return err
	}
	ch := make(chan gigaMsg, piecesAhead+1)
	p.mu.Lock()
	p.subs[id] = ch
	p.mu.Unlock()
	done := false
	defer func() {
		p.mu.Lock()
		delete(p.subs, id)
		p.moved = time.Now()
		p.mu.Unlock()
		if !done {
			go p.send(map[string]any{"id": id, "drop": true}, false)
		}
	}()
	ended := errors.New("GigaAM ended, see " + filepath.Join(e.dir, "giga.log"))
	load := time.NewTimer(gigaLoadLimit)
	defer load.Stop()
	select {
	case <-p.ready:
	case <-p.dead:
		return ended
	case <-cancel:
		return nil
	case <-load.C:
		p.cmd.Process.Kill()
		return errors.New("GigaAM didn't load in time")
	}
	var wait []byte
	ahead, most := piecesAhead, pieceMost
	if whole {
		ahead, most = 1, wholeMost
	}
	last, asked := false, false
	for away := 0; ; {
		for away < ahead && !asked {
			if len(wait) == 0 && !last {
				wait, last = next()
			}
			m := map[string]any{"id": id}
			if n := min(most, len(wait)); n > 0 {
				m["audio"] = base64.StdEncoding.EncodeToString(wait[:n])
				wait = wait[n:]
				if whole {
					m["whole"] = true
				}
			} else if last {
				m["end"], asked = true, true
			} else {
				break
			}
			if err := p.send(m, true); err != nil {
				return err
			}
			away++
		}
		select {
		case <-cancel:
			return nil
		case <-p.dead:
			return ended
		case <-more:
		case m := <-ch:
			away--
			if m.Error != "" {
				return errors.New(m.Error)
			}
			done = m.Done
			if m.Text != "" || m.Done {
				heard(m.Text, m.Done)
			}
			if m.Done {
				return nil
			}
		}
	}
}
