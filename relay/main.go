// steno-relay connects the user's apps to steno on their Mac, so that the Mac needs no open port.
// Apart from the public keys of the handshake, everything is encrypted between the app and the Mac
// (../tunnel.go): the relay moves frames it can't read, and stores nothing.
//
//	GET /v1/mac?id=<mac id>   the Mac: signs a challenge with the key whose hash is its ID, then
//	                          carries every app's frames as channel (uint32) ‖ kind ‖ payload,
//	                          kind 1 open, 2 data, 3 close
//	GET /v1/app?id=<mac id>   an app: plain frames, forwarded on a channel of its own
//	GET /healthz
//
// STENO_MACS lists the IDs of the Macs it serves, with commas; nobody else can use it. It began as
// Hegemon's relay.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

const (
	frameOpen  = 1
	frameData  = 2
	frameClose = 3

	maxFrame     = 1<<20 + 1024
	maxApps      = 64
	maxQueue     = 4 << 20 // bytes waiting for an app that reads slowly
	writeTimeout = 20 * time.Second
	authTimeout  = 10 * time.Second

	// Close codes the clients know.
	codeOffline = 4404
	codeTooMany = 4429
)

var (
	appPing = 15 * time.Second
	macPing = 5 * time.Second // more often: who dictates should hear soon that the Mac is gone
	// A Mac that fell asleep says nothing, and its connection looks alive until the next ping: a
	// new app has it checked at once, so as to hear "offline" soon.
	checkTimeout = 3 * time.Second
)

// What the Mac signs is this and then the relay's challenge.
const authContext = "steno-relay-v1"

func macID(key ed25519.PublicKey) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:16])
}

type mac struct {
	conn *websocket.Conn
	ctx  context.Context
	mu   sync.Mutex
	apps map[uint32]*app
	next uint32
}

type app struct {
	conn   *websocket.Conn
	out    chan []byte // nil: the Mac closed the channel
	queued atomic.Int64
}

type relay struct {
	allowed []string
	mu      sync.Mutex
	macs    map[string]*mac
	apps    atomic.Int64
}

func write(ctx context.Context, c *websocket.Conn, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return c.Write(ctx, websocket.MessageBinary, data)
}

func frame(ch uint32, kind byte, payload []byte) []byte {
	f := make([]byte, 5+len(payload))
	binary.BigEndian.PutUint32(f, ch)
	f[4] = kind
	copy(f[5:], payload)
	return f
}

func alive(ctx context.Context, c *websocket.Conn, within time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	return c.Ping(ctx) == nil
}

func keepalive(ctx context.Context, c *websocket.Conn, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !alive(ctx, c, every) {
				c.CloseNow()
				return
			}
		}
	}
}

func (rl *relay) serveMac(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !slices.Contains(rl.allowed, id) {
		http.Error(w, "not a Mac of this relay", http.StatusForbidden)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(maxFrame + 5)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	nonce := make([]byte, 32)
	rand.Read(nonce)
	hello, _ := json.Marshal(map[string][]byte{"challenge": nonce})
	if c.Write(ctx, websocket.MessageText, hello) != nil {
		return
	}
	actx, acancel := context.WithTimeout(ctx, authTimeout)
	_, data, err := c.Read(actx)
	acancel()
	if err != nil {
		return
	}
	var auth struct{ Key, Sig []byte }
	json.Unmarshal(data, &auth)
	if len(auth.Key) != ed25519.PublicKeySize || macID(auth.Key) != id ||
		!ed25519.Verify(auth.Key, append([]byte(authContext), nonce...), auth.Sig) {
		c.Close(websocket.StatusPolicyViolation, "bad signature")
		return
	}
	if c.Write(ctx, websocket.MessageText, []byte(`{"ok":true}`)) != nil {
		return
	}

	m := &mac{conn: c, ctx: ctx, apps: map[uint32]*app{}}
	rl.mu.Lock()
	old := rl.macs[id]
	rl.macs[id] = m
	rl.mu.Unlock()
	if old != nil { // the Mac reconnected; its apps do too
		old.conn.CloseNow()
	}
	log.Printf("mac %s… connected", id[:8])
	defer func() {
		rl.mu.Lock()
		if rl.macs[id] == m {
			delete(rl.macs, id)
		}
		rl.mu.Unlock()
		m.mu.Lock()
		apps := m.apps
		m.apps = nil
		m.mu.Unlock()
		for _, a := range apps {
			go a.conn.Close(codeOffline, "mac went offline")
		}
		log.Printf("mac %s… disconnected", id[:8])
	}()
	go keepalive(ctx, c, macPing)

	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		if len(data) < 5 {
			continue
		}
		ch, kind, payload := binary.BigEndian.Uint32(data), data[4], data[5:]
		m.mu.Lock()
		a := m.apps[ch]
		if kind == frameClose {
			delete(m.apps, ch)
		}
		m.mu.Unlock()
		if a == nil {
			continue
		}
		switch kind {
		case frameData:
			// Never waits for one app: the others' words come through here too.
			if a.queued.Add(int64(len(payload))) > maxQueue {
				a.conn.CloseNow()
				continue
			}
			select {
			case a.out <- payload:
			default:
				a.conn.CloseNow()
			}
		case frameClose:
			close(a.out)
		}
	}
}

// send passes the Mac's frames on to the app, in its own time.
func (a *app) send(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case b, ok := <-a.out:
			if !ok {
				a.conn.Close(websocket.StatusNormalClosure, "")
				return
			}
			if write(ctx, a.conn, b) != nil {
				a.conn.CloseNow()
				return
			}
			a.queued.Add(-int64(len(b)))
		}
	}
}

func (rl *relay) serveApp(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(maxFrame)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	rl.mu.Lock()
	m := rl.macs[r.URL.Query().Get("id")]
	rl.mu.Unlock()
	if m == nil {
		c.Close(codeOffline, "mac offline")
		return
	}
	a := &app{conn: c, out: make(chan []byte, 1024)}
	m.mu.Lock()
	if m.apps == nil || len(m.apps) >= maxApps {
		gone := m.apps == nil
		m.mu.Unlock()
		if gone {
			c.Close(codeOffline, "mac offline")
		} else {
			c.Close(codeTooMany, "too many connections")
		}
		return
	}
	m.next++
	ch := m.next
	m.apps[ch] = a
	m.mu.Unlock()
	rl.apps.Add(1)
	defer func() {
		rl.apps.Add(-1)
		m.mu.Lock()
		_, still := m.apps[ch]
		delete(m.apps, ch)
		m.mu.Unlock()
		if still {
			write(m.ctx, m.conn, frame(ch, frameClose, nil))
		}
	}()
	if write(m.ctx, m.conn, frame(ch, frameOpen, nil)) != nil {
		c.Close(codeOffline, "mac offline")
		return
	}
	go func() {
		if !alive(m.ctx, m.conn, checkTimeout) {
			m.conn.CloseNow() // its other apps hear it too
		}
	}()
	go a.send(ctx)
	go keepalive(ctx, c, appPing)

	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		if write(m.ctx, m.conn, frame(ch, frameData, data)) != nil {
			c.Close(codeOffline, "mac went offline")
			return
		}
	}
}

func (rl *relay) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/mac", rl.serveMac)
	mux.HandleFunc("GET /v1/app", rl.serveApp)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		rl.mu.Lock()
		n := len(rl.macs)
		rl.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]int64{"macs": int64(n), "apps": rl.apps.Load()})
	})
	return mux
}

func newRelay(macs string) *relay {
	return &relay{macs: map[string]*mac{}, allowed: strings.FieldsFunc(macs, func(r rune) bool { return r == ',' || r == ' ' })}
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	rl := newRelay(os.Getenv("STENO_MACS"))
	srv := &http.Server{Addr: ":" + port, Handler: rl.routes(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	log.Printf("steno-relay on :%s for %d Macs", port, len(rl.allowed))
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
