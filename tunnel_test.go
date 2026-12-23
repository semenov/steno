package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// The relay itself, in a process of its own, as on the server.
func startRelay(t *testing.T, macs string) string {
	bin := filepath.Join(t.TempDir(), "relay")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = "relay"
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	run := exec.Command(bin)
	run.Env = append(os.Environ(), "PORT="+addr[strings.LastIndex(addr, ":")+1:], "STENO_MACS="+macs)
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { run.Process.Kill(); run.Wait() })
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if r, err := http.Get("http://" + addr + "/healthz"); err == nil {
			r.Body.Close()
			return "ws://" + addr
		}
	}
	t.Fatal("the relay didn't start")
	return ""
}

func throughRelay(t *testing.T) (*fixture, *identity, string) {
	f := start(t)
	id, err := loadIdentity(f.sv.dir + "-id")
	if err != nil {
		t.Fatal(err)
	}
	relay := startRelay(t, "someone, "+id.macID())
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go (&tunnel{sv: f.sv, id: id, url: relay}).run(ctx)
	waitMacs(t, relay, 1)
	return f, id, relay
}

func waitMacs(t *testing.T, relay string, n int) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		r, err := http.Get(strings.Replace(relay, "ws", "http", 1) + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		var h struct{ Macs int }
		json.NewDecoder(r.Body).Decode(&h)
		r.Body.Close()
		if h.Macs == n {
			return
		}
	}
	t.Fatal("the Mac isn't at the relay")
}

// appSide is an app at the other end, as swift/ does it, from nothing but its link.
type appSide struct {
	*testing.T
	c          *websocket.Conn
	seal, open *sealer
	seen       [][]byte // what the relay saw
}

func dialLink(t *testing.T, link string) *appSide {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	p := strings.Split(strings.Trim(u.Path, "/"), "/")
	macKey, _ := base64.RawURLEncoding.DecodeString(p[1])
	ctx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	c, _, err := websocket.Dial(ctx, "ws://"+u.Host+"/v1/app?id="+p[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	a := &appSide{T: t, c: c}
	mine, _ := ecdh.X25519().GenerateKey(rand.Reader)
	b, _ := json.Marshal(map[string][]byte{"eph": mine.PublicKey().Bytes()})
	if err := c.Write(ctx, websocket.MessageBinary, b); err != nil {
		t.Fatal(err)
	}
	_, b, err = c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var w struct{ Eph []byte }
	json.Unmarshal(b, &w)
	static, _ := ecdh.X25519().NewPublicKey(macKey)
	oneTime, _ := ecdh.X25519().NewPublicKey(w.Eph)
	s1, _ := mine.ECDH(static)
	s2, _ := mine.ECDH(oneTime)
	a.seal, a.open, err = tunnelKeys(s1, s2, macKey, mine.PublicKey().Bytes(), w.Eph)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (a *appSide) send(kind byte, b []byte) {
	a.Helper()
	f := a.seal.seal(append([]byte{kind}, b...))
	a.seen = append(a.seen, f)
	if err := a.c.Write(context.Background(), websocket.MessageBinary, f); err != nil {
		a.Fatal(err)
	}
}

func (a *appSide) json(v any) { a.Helper(); b, _ := json.Marshal(v); a.send(0, b) }

func (a *appSide) read() (m streamAnswer) {
	a.Helper()
	ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	_, f, err := a.c.Read(ctx)
	if err != nil {
		a.Fatal(err)
	}
	a.seen = append(a.seen, f)
	b, err := a.open.open(f)
	if err != nil || b[0] != 0 {
		a.Fatal(err, b)
	}
	json.Unmarshal(b[1:], &m)
	return
}

func (a *appSide) last() (m streamAnswer) {
	a.Helper()
	for !m.Final && m.Error == "" {
		m = a.read()
	}
	return
}

func TestRelayStream(t *testing.T) {
	f, id, relay := throughRelay(t)
	link := id.link(relay, f.key)
	idle := dialLink(t, link) // another connection beside it, with a stuck reader
	idle.json(map[string]any{"key": f.key})

	a := dialLink(t, link)
	a.json(map[string]any{"key": f.key})
	if m := a.read(); m.Session == "" {
		t.Fatalf("%+v", m)
	}
	a.send(1, tone(half, 3000))
	if m := a.read(); m.Text == nil || *m.Text != "слово" {
		t.Fatalf("%+v", m)
	}
	a.json(map[string]any{"end": true})
	if m := a.last(); *m.Text != "слово 16000, Claude." {
		t.Fatalf("%+v", m)
	}
	for _, s := range a.seen {
		if bytes.Contains(s, []byte("слово")) || bytes.Contains(s, []byte(f.key)) || bytes.Contains(s, []byte(`"text"`)) {
			t.Fatal("the relay could read it")
		}
	}
	if _, _, err := a.c.Read(context.Background()); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatal(err)
	}
}

func TestRelayFile(t *testing.T) {
	f, id, relay := throughRelay(t)
	pcm := tone(60*bytesPerSec, 3000)
	file := append(wavHeader(len(pcm)), pcm...)
	a := dialLink(t, id.link(relay, f.key))
	a.json(map[string]any{"key": f.key, "file": true})
	have := *a.read().Have
	for at := 0; at < len(file); {
		for at-have > 1<<20-64<<10 {
			have = *a.read().Have
		}
		to := min(at+64<<10, len(file))
		a.send(1, file[at:to])
		at = to
	}
	a.json(map[string]any{"end": true})
	if m := a.last(); !m.Final || !strings.HasSuffix(*m.Text, " 1920000, Claude.") || m.Seconds != 60 {
		t.Fatalf("%+v %q", m, *m.Text)
	}
	a = dialLink(t, id.link(relay, f.key))
	a.json(map[string]any{"key": f.key, "file": true})
	a.send(1, []byte("not audio"))
	a.json(map[string]any{"end": true})
	if m := a.last(); m.Code != "audio" {
		t.Fatalf("%+v", m)
	}
}

func TestRelayRefuses(t *testing.T) {
	f, id, relay := throughRelay(t)
	a := dialLink(t, id.link(relay, "steno_wrong"))
	a.json(map[string]any{"key": "steno_wrong"})
	if m := a.read(); m.Code != "key" {
		t.Fatalf("%+v", m)
	}
	a = dialLink(t, id.link(relay, f.key)) // a frame repeated by the relay
	a.json(map[string]any{"key": f.key})
	a.read()
	if err := a.c.Write(context.Background(), websocket.MessageBinary, a.seen[0]); err != nil {
		t.Fatal(err)
	}
	ctx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	if _, _, err := a.c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatal(err)
	}
	if _, r, err := websocket.Dial(ctx, relay+"/v1/mac?id="+strings.Repeat("0", 32), nil); err == nil || r.StatusCode != 403 {
		t.Fatal("a Mac it doesn't know")
	}
	c, _, err := websocket.Dial(ctx, relay+"/v1/mac?id="+id.macID(), nil) // this Mac's ID, without its key
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	c.Read(ctx)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	b, _ := json.Marshal(map[string][]byte{"key": other.Public().(ed25519.PublicKey), "sig": make([]byte, 64)})
	c.Write(ctx, websocket.MessageText, b)
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatal(err)
	}
}

// An app hears soon that the Mac isn't there: at once when it's gone, in 3 s when it fell asleep
// with its connection open.
func TestRelayOffline(t *testing.T) {
	id, _ := loadIdentity(t.TempDir())
	relay := startRelay(t, id.macID())
	offline := func(most time.Duration) {
		t.Helper()
		ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		t0 := time.Now()
		c, _, err := websocket.Dial(ctx, relay+"/v1/app?id="+id.macID(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer c.CloseNow()
		if _, _, err = c.Read(ctx); websocket.CloseStatus(err) != 4404 || time.Since(t0) > most {
			t.Fatal(err, time.Since(t0))
		}
	}
	offline(time.Second)

	ctx := context.Background()
	c, _, err := websocket.Dial(ctx, relay+"/v1/mac?id="+id.macID(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_, b, _ := c.Read(ctx)
	var ch struct{ Challenge []byte }
	json.Unmarshal(b, &ch)
	key := ed25519.NewKeyFromSeed(id.Sign)
	b, _ = json.Marshal(map[string][]byte{"key": key.Public().(ed25519.PublicKey), "sig": ed25519.Sign(key, append([]byte(relayAuthContext), ch.Challenge...))})
	c.Write(ctx, websocket.MessageText, b)
	c.Read(ctx) // and from here on it reads nothing, so it answers no ping
	waitMacs(t, relay, 1)
	offline(4 * time.Second)
}
