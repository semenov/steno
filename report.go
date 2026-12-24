package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
)

// What `steno check | setup | status | update | remove` say: for people, or with --json a line of
// JSON per event, for the app that runs them (docs/install.md).

// codedError is one an app can tell from others.
type codedError struct{ code, text string }

func (e *codedError) Error() string { return e.text }

func coded(code, format string, a ...any) error { return &codedError{code, fmt.Sprintf(format, a...)} }

func codeOf(err error) string {
	var c *codedError
	switch {
	case errors.As(err, &c):
		return c.code
	case errors.Is(err, syscall.ENOSPC):
		return "disk"
	}
	return "failed"
}

type reporter struct {
	json bool
	out  io.Writer
	line bool // a progress line stands unfinished
	last time.Time
	told int64
}

func newReporter(asJSON bool) *reporter { return &reporter{json: asJSON, out: os.Stdout} }

func (r *reporter) event(kind string, more map[string]any) {
	more["event"] = kind
	b, _ := json.Marshal(more)
	fmt.Fprintf(r.out, "%s\n", b)
}

func (r *reporter) say(format string, a ...any) {
	if r.json {
		return
	}
	r.endLine()
	fmt.Fprintf(r.out, format+"\n", a...)
}

func (r *reporter) endLine() {
	if r.line {
		fmt.Fprintln(r.out)
		r.line = false
	}
}

var setupSteps = []struct{ id, text string }{
	{"check", "Checking this Mac"},
	{"download", "Downloading"},
	{"unpack", "Unpacking"},
	{"try", "Trying the model"},
	{"service", "Starting the service"},
}

func (r *reporter) step(id string) {
	for i, s := range setupSteps {
		if s.id == id {
			r.last = time.Time{}
			if r.json {
				r.event("step", map[string]any{"step": id, "n": i + 1, "of": len(setupSteps)})
			} else {
				r.say("%s", s.text)
			}
		}
	}
}

func (r *reporter) progress(step string) func(done, total int64) {
	r.told = -1
	return func(done, total int64) {
		if done == r.told {
			return
		}
		r.told = done
		if r.json {
			r.event("progress", map[string]any{"step": step, "done": done, "total": total})
			return
		}
		if !isTerminal(os.Stdout) && done < total && time.Since(r.last) < 10*time.Second {
			return // a log gets a line now and then
		}
		r.last = time.Now()
		if isTerminal(os.Stdout) {
			fmt.Fprintf(r.out, "\r  %d of %d MB ", done/1e6, total/1e6)
			r.line = true
		} else {
			fmt.Fprintf(r.out, "  %d of %d MB\n", done/1e6, total/1e6)
		}
	}
}

// failed ends a command that didn't work out.
func (r *reporter) failed(err error) error {
	if r.json {
		r.event("error", map[string]any{"code": codeOf(err), "error": err.Error()})
		return errReported
	}
	r.endLine()
	return err
}

// errReported: it's said already, only the exit code is left.
var errReported = errors.New("")

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// options takes --json, --name value and --name=value out of a command's arguments. known says
// which there are, and whether they have a value.
func options(args []string, known map[string]bool) (map[string]string, error) {
	got := map[string]string{}
	for i := 0; i < len(args); i++ {
		name, value, has := strings.Cut(strings.TrimPrefix(args[i], "--"), "=")
		takes, ok := known[name]
		if !ok || !strings.HasPrefix(args[i], "--") || has && !takes {
			return nil, coded("usage", "%s isn't an option of this command", args[i])
		}
		if takes && !has {
			if i++; i == len(args) {
				return nil, coded("usage", "--%s needs a value", name)
			}
			value = args[i]
		}
		got[name] = value
	}
	return got, nil
}
