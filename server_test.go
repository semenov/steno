package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A stand-in for the model's process: a word per piece of audio. With a file "die" or "hang"
// beside it, it does that once, at the second piece.
const fakeGiga = `#!/usr/bin/env python3
import json,os,sys,time,base64
here=os.path.dirname(os.path.abspath(__file__))
def once(name):
    p=os.path.join(here,name)
    if os.path.exists(p): os.remove(p); return True
n=0; heard={}
print('{"ready":true}',flush=True)
for l in sys.stdin:
    m=json.loads(l); id=m["id"]
    if m.get("audio"):
        n+=1; heard[id]=heard.get(id,0)+len(base64.b64decode(m["audio"]))
        if n==2 and once("die"): sys.exit(1)
        if n==2 and once("hang"): time.sleep(60)
        print(json.dumps({"id":id,"text":" слово"}),flush=True)
    if m.get("end"): print(json.dumps({"id":id,"text":" %d, клод."%heard.get(id,0),"done":True}),flush=True)
`

type fixture struct {
	*testing.T
	sv   *server
	url  string
	key  string
	fake string
}

func start(t *testing.T) *fixture {
	dir := t.TempDir()
	fake := filepath.Join(dir, "python")
	os.WriteFile(fake, []byte(fakeGiga), 0o700)
	e := &engine{python: fake, dir: dir, stall: time.Second}
	return serveWith(t, dir, e, fake)
}

func serveWith(t *testing.T, dir string, e *engine, fake string) *fixture {
	sv := newServer(dir, e)
	key, err := sv.apps.add("test")
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(sv.handler())
	t.Cleanup(func() { sv.close(); h.CloseClientConnections(); h.Close() })
	return &fixture{t, sv, h.URL, key, fake}
}

func (f *fixture) dial(key string) (*websocket.Conn, *http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return websocket.Dial(ctx, f.url+"/v1/stream", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + key}}})
}

type client struct {
	f  *fixture
	c  *websocket.Conn
	id string
}

func (f *fixture) open(hello any) (*client, streamAnswer) {
	f.Helper()
	c, _, err := f.dial(f.key)
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { c.CloseNow() })
	cl := &client{f: f, c: c}
	cl.send(hello)
	a := cl.read()
	cl.id = a.Session
	return cl, a
}

func (c *client) send(v any) {
	c.f.Helper()
	b, _ := json.Marshal(v)
	if err := c.c.Write(context.Background(), websocket.MessageText, b); err != nil {
		c.f.Fatal(err)
	}
}

func (c *client) audio(pcm []byte) {
	c.f.Helper()
	if err := c.c.Write(context.Background(), websocket.MessageBinary, pcm); err != nil {
		c.f.Fatal(err)
	}
}

func (c *client) read() (a streamAnswer) {
	c.f.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, b, err := c.c.Read(ctx)
	if err != nil {
		c.f.Fatal(err)
	}
	json.Unmarshal(b, &a)
	return
}

func (c *client) until(ok func(streamAnswer) bool) streamAnswer {
	c.f.Helper()
	for {
		if a := c.read(); ok(a) {
			return a
		} else if a.Error != "" || a.Final {
			c.f.Fatalf("got %+v %q", a, *a.Text)
		}
	}
}

func isFinal(a streamAnswer) bool { return a.Final }
func says(s string) func(streamAnswer) bool {
	return func(a streamAnswer) bool { return a.Text != nil && *a.Text == s }
}

const half = bytesPerSec / 2

func TestStream(t *testing.T) {
	f := start(t)
	for range 2 { // the same process serves the next one
		c, _ := f.open(map[string]any{})
		c.audio(tone(half, 3000))
		c.until(says("слово"))
		c.audio(tone(half, 3000))
		c.until(says("слово слово"))
		c.send(map[string]bool{"end": true})
		c.until(func(a streamAnswer) bool { return a.Final && *a.Text == "слово слово 32000, Claude." })
	}
	if _, err := os.Stat(f.sv.recordings); err == nil {
		t.Fatal("kept, and nobody asked for it")
	}
}

func TestStreamTerms(t *testing.T) {
	f := start(t)
	c, _ := f.open(map[string]any{"terms": []any{"Tailscale", map[string]any{"write": "WORD", "heard": []string{"слово"}}}})
	c.audio(tone(half, 3000))
	c.until(says("WORD"))
	c, a := f.open(map[string]any{"terms": []any{5}})
	if a.Code != "bad_request" {
		t.Fatalf("%+v", a)
	}
}

// The connection goes, the recording doesn't: the app comes back and sends what's missing.
func TestStreamResumes(t *testing.T) {
	f := start(t)
	c, _ := f.open(map[string]any{})
	c.audio(tone(half, 3000))
	c.until(says("слово"))
	c.c.CloseNow()
	d, a := f.open(map[string]any{"session": c.id})
	if a.Have == nil || *a.Have != half {
		t.Fatalf("%+v", a)
	}
	d.until(says("слово")) // shown at once
	d.audio(tone(half, 3000))
	d.send(map[string]bool{"end": true})
	d.until(isFinal)
	d, _ = f.open(map[string]any{"session": c.id}) // lost right after the end: the text is still there
	d.until(isFinal)

	other, _ := f.sv.apps.add("other")
	f.key = other
	if _, a := f.open(map[string]any{"session": c.id}); a.Code != "gone" {
		t.Fatalf("another app's session: %+v", a)
	}
}

func TestStreamTakenOver(t *testing.T) {
	f := start(t)
	c, _ := f.open(map[string]any{})
	d, _ := f.open(map[string]any{"session": c.id})
	if a := c.read(); a.Code != "taken" {
		t.Fatalf("%+v", a)
	}
	d.audio(tone(half, 3000))
	d.send(map[string]bool{"end": true})
	d.until(isFinal)
}

// The process dies, or stops answering: a new one hears the whole recording again.
func TestGigaFails(t *testing.T) {
	for _, how := range []string{"die", "hang"} {
		t.Run(how, func(t *testing.T) {
			f := start(t)
			os.WriteFile(filepath.Join(filepath.Dir(f.fake), how), nil, 0o600)
			c, _ := f.open(map[string]any{})
			c.audio(tone(half, 3000))
			c.until(says("слово"))
			c.audio(tone(half, 3000))
			c.send(map[string]bool{"end": true})
			if a := c.until(isFinal); !strings.HasSuffix(*a.Text, " 32000, Claude.") {
				t.Fatalf("%q", *a.Text)
			}
		})
	}
}

func TestGigaMissing(t *testing.T) {
	f := start(t)
	os.Remove(f.fake)
	c, _ := f.open(map[string]any{})
	if a := c.read(); a.Code != "engine" || a.Error == "" {
		t.Fatalf("%+v", a)
	}
}

func TestKeys(t *testing.T) {
	f := start(t)
	if _, r, err := f.dial("steno_wrong"); err == nil || r.StatusCode != 401 {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(f.sv.apps.path)
	if strings.Contains(string(b), f.key) {
		t.Fatal("the key itself is on the disk")
	}
	c, _ := f.open(map[string]any{})
	if err := f.sv.apps.revoke("test"); err != nil {
		t.Fatal(err)
	}
	f.sv.tidyOnce()
	if a := c.read(); a.Error == "" {
		t.Fatalf("%+v", a)
	}
	if _, r, err := f.dial(f.key); err == nil || r.StatusCode != 401 {
		t.Fatal("a revoked key works")
	}
}

func TestKeep(t *testing.T) {
	f := start(t)
	f.sv.apps.keep("test", true)
	pcm := tone(half, 3000)
	c, _ := f.open(map[string]any{})
	c.audio(pcm)
	c.send(map[string]bool{"end": true})
	c.until(isFinal)
	c, _ = f.open(map[string]any{})
	c.audio(pcm)
	c.until(says("слово"))
	c.send(map[string]bool{"drop": true})
	var files []string
	for end := time.Now().Add(5 * time.Second); len(files) < 2 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		files, _ = filepath.Glob(filepath.Join(f.sv.recordings, "test", "*", "*.json"))
	}
	dropped := 0
	for _, p := range files {
		var r recordingInfo
		b, _ := os.ReadFile(p)
		json.Unmarshal(b, &r)
		if r.Dropped {
			dropped++
		} else if r.Text != "слово 16000, Claude." || r.Seconds != 0.5 {
			t.Errorf("%+v", r)
		}
		if wav, _ := os.ReadFile(strings.TrimSuffix(p, ".json") + ".wav"); !bytes.Equal(wav[44:], pcm) {
			t.Error("another audio")
		}
	}
	if len(files) != 2 || dropped != 1 {
		t.Fatalf("%v, %d dropped", files, dropped)
	}
}

func (f *fixture) post(body io.Reader, terms string) (int, map[string]any) {
	f.Helper()
	r, _ := http.NewRequest("POST", f.url+"/v1/transcribe", body)
	r.Header.Set("Authorization", "Bearer "+f.key)
	r.Header.Set("Steno-Terms", terms)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		f.Fatal(err)
	}
	defer resp.Body.Close()
	var a map[string]any
	json.NewDecoder(resp.Body).Decode(&a)
	return resp.StatusCode, a
}

func TestFile(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	f := start(t)
	pcm := append(tone(12*bytesPerSec, 3000), tone(bytesPerSec, 0)...)
	pcm = append(pcm, tone(17*bytesPerSec, 3000)...)
	st, a := f.post(bytes.NewReader(append(wavHeader(len(pcm)), pcm...)), "")
	if st != 200 || a["text"] != "слово слово 960000, Claude." || a["seconds"] != 30.0 {
		t.Fatal(st, a)
	}
	if st, a = f.post(strings.NewReader("not audio at all"), ""); st != 400 || a["code"] != "audio" {
		t.Fatal(st, a)
	}
	if st, a = f.post(strings.NewReader(""), "{"); st != 400 || a["code"] != "bad_request" {
		t.Fatal(st, a)
	}
	if left, _ := os.ReadDir(f.sv.dir); len(left) != 0 {
		t.Fatal("files left", left)
	}
}

// A file is cut in the pauses, and all of it is read.
func TestCutPiece(t *testing.T) {
	var pcm []byte
	for range 6 {
		pcm = append(append(pcm, tone(13*bytesPerSec, 3000)...), tone(bytesPerSec, 0)...)
	}
	for at, n := 0, 0; at < len(pcm); n++ {
		to := cutPiece(pcm, at)
		if to <= at || to-at > wholeMost {
			t.Fatal(at, to)
		}
		if sec := float64(to%(14*bytesPerSec)) / bytesPerSec; sec > 0 && sec < 13 {
			t.Fatalf("cut in speech, at %.1f s", float64(to)/bytesPerSec)
		}
		at = to
	}
}
