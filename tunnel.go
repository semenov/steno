package main

import (
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/chacha20poly1305"
)

// The Mac's side of the relay (relay/): one WebSocket to it, a channel for each connection of an
// app. What the relay carries is encrypted between the app and this Mac:
//
//	app → mac  {"eph": the app's one-time X25519 key}
//	mac → app  {"eph": the Mac's one-time key}
//
// Keys: HKDF-SHA256 over DH(mac, app one-time) ‖ DH(mac one-time, app one-time), the salt being
// SHA-256("steno-tunnel-v1" ‖ the Mac's key ‖ app one-time ‖ mac one-time), "app to mac" and "mac to
// app". An app has the Mac's key from its link, so nobody else, the relay too, can pass for the
// Mac; the one-time keys keep old recordings closed even if the Mac's key gets out. The app proves
// itself with its steno key in its first encrypted message. Messages are ChaCha20-Poly1305 with a
// counter as the nonce, which isn't sent: a frame dropped, repeated or moved breaks the channel.
// The first byte of a message: 0 text, 1 binary.

const (
	frameOpen  = 1
	frameData  = 2
	frameClose = 3

	relayAuthContext = "steno-relay-v1"
	tunnelContext    = "steno-tunnel-v1"
	tunnelQueue      = 4 << 20 // an app stays 1 MB ahead of what steno said it has
)

// ---- who this Mac is ----

type identity struct {
	Sign []byte `json:"sign"` // Ed25519 seed, for the relay
	DH   []byte `json:"dh"`   // X25519 private key, for the apps
}

func loadIdentity(state string) (*identity, error) {
	path := filepath.Join(state, "identity.json")
	b, err := os.ReadFile(path)
	if err == nil {
		id := &identity{}
		if err := json.Unmarshal(b, id); err != nil || len(id.Sign) != ed25519.SeedSize || len(id.DH) != 32 {
			return nil, fmt.Errorf("%s is damaged", path)
		}
		return id, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	dh, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	id := &identity{Sign: make([]byte, ed25519.SeedSize), DH: dh.Bytes()}
	rand.Read(id.Sign)
	b, _ = json.Marshal(id)
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) { // another steno command made it just now
		time.Sleep(100 * time.Millisecond)
		return loadIdentity(state)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	_, err = f.Write(b)
	return id, err
}

func (id *identity) macID() string {
	sum := sha256.Sum256(ed25519.NewKeyFromSeed(id.Sign).Public().(ed25519.PublicKey))
	return hex.EncodeToString(sum[:16])
}

func (id *identity) dh() *ecdh.PrivateKey {
	k, err := ecdh.X25519().NewPrivateKey(id.DH)
	if err != nil {
		panic(err) // its length was checked
	}
	return k
}

// link is all an app needs to reach this Mac: steno://<relay>/<mac id>/<the Mac's key>#<app's key>.
func (id *identity) link(relay, key string) string {
	host, ok := strings.CutPrefix(relay, "wss://")
	query := ""
	if !ok {
		host, query = strings.TrimPrefix(relay, "ws://"), "?plain=1" // tests
	}
	return fmt.Sprintf("steno://%s/%s/%s%s#%s", strings.TrimSuffix(host, "/"), id.macID(),
		base64.RawURLEncoding.EncodeToString(id.dh().PublicKey().Bytes()), query, key)
}

// ---- encryption ----

type sealer struct {
	aead cipher.AEAD
	n    uint64
}

func (s *sealer) nonce() []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint64(b[4:], s.n)
	s.n++
	return b
}

func (s *sealer) seal(plain []byte) []byte           { return s.aead.Seal(nil, s.nonce(), plain, nil) }
func (s *sealer) open(sealed []byte) ([]byte, error) { return s.aead.Open(nil, s.nonce(), sealed, nil) }

// tunnelKeys: the two secrets come in the same order on both sides.
func tunnelKeys(static, oneTime, macKey, appEph, macEph []byte) (toMac, toApp *sealer, err error) {
	h := sha256.New()
	for _, b := range [][]byte{[]byte(tunnelContext), macKey, appEph, macEph} {
		h.Write(b)
	}
	salt := h.Sum(nil)
	key := func(info string) *sealer {
		k, e := hkdf.Key(sha256.New, append(append([]byte(nil), static...), oneTime...), salt, info, chacha20poly1305.KeySize)
		if e != nil {
			err = e
			return nil
		}
		a, e := chacha20poly1305.New(k)
		if e != nil {
			err = e
		}
		return &sealer{aead: a}
	}
	return key("app to mac"), key("mac to app"), err
}

// ---- the connection to the relay ----

type tunnel struct {
	sv  *server
	id  *identity
	url string
}

func (t *tunnel) run(ctx context.Context) {
	wait := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := t.connect(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > 30*time.Second || errors.Is(err, errWoke) {
			wait = time.Second
		}
		log.Printf("relay: %v; again in %s", err, wait)
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, 15*time.Second)
	}
}

var errWoke = errors.New("the Mac was asleep")

// awake returns when the Mac has slept: the clock on the wall went on, the other one didn't. The
// connection is dead then, and only a ping's timeout would tell.
func awake(ctx context.Context) error {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for last := time.Now(); ; {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			now := time.Now()
			if now.Round(0).Sub(last.Round(0))-now.Sub(last) > 5*time.Second {
				return errWoke
			}
			last = now
		}
	}
}

func (t *tunnel) connect(parent context.Context) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	dctx, done := context.WithTimeout(ctx, 15*time.Second)
	defer done()
	c, resp, err := websocket.Dial(dctx, strings.TrimSuffix(t.url, "/")+"/v1/mac?id="+t.id.macID(), nil)
	if err != nil {
		if resp != nil && resp.StatusCode == 403 {
			return fmt.Errorf("it doesn't know this Mac, %s (STENO_MACS)", t.id.macID())
		}
		return err
	}
	defer c.CloseNow()
	c.SetReadLimit(messageMost + 2048)
	_, b, err := c.Read(dctx)
	if err != nil {
		return err
	}
	var ch struct{ Challenge []byte }
	if json.Unmarshal(b, &ch) != nil || len(ch.Challenge) != 32 {
		return errors.New("this isn't steno's relay")
	}
	key := ed25519.NewKeyFromSeed(t.id.Sign)
	auth, _ := json.Marshal(map[string][]byte{"key": key.Public().(ed25519.PublicKey),
		"sig": ed25519.Sign(key, append([]byte(relayAuthContext), ch.Challenge...))})
	if err := c.Write(dctx, websocket.MessageText, auth); err != nil {
		return err
	}
	if _, _, err = c.Read(dctx); err != nil {
		return err
	}
	log.Printf("relay: connected to %s", t.url)

	go func() { cancel(awake(ctx)) }()
	go func() {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				pctx, done := context.WithTimeout(ctx, 10*time.Second)
				err := c.Ping(pctx)
				done()
				if err != nil {
					cancel(errors.New("no answer to a ping"))
				}
			}
		}
	}()

	chans := map[uint32]*tunnelWire{} // only this loop touches it
	for {
		_, f, err := c.Read(ctx)
		if err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			return err
		}
		if len(f) < 5 {
			continue
		}
		id, payload := binary.BigEndian.Uint32(f), f[5:]
		switch f[4] {
		case frameOpen:
			w := &tunnelWire{relay: c, ch: id, in: make(chan []byte, 4096)}
			w.ctx, w.cancel = context.WithCancel(ctx)
			chans[id] = w
			go t.serve(w)
		case frameClose:
			if w := chans[id]; w != nil {
				w.cancel()
				delete(chans, id)
			}
		case frameData:
			w := chans[id]
			if w == nil {
				continue
			}
			w.mu.Lock()
			w.queued += len(payload)
			over := w.queued > tunnelQueue
			w.mu.Unlock()
			if !over {
				select {
				case w.in <- payload:
					continue
				default:
				}
			}
			w.cancel() // one app doesn't hold the others back
			delete(chans, id)
		}
	}
}

func (t *tunnel) serve(w *tunnelWire) {
	defer w.close("")
	hctx, done := context.WithTimeout(w.ctx, 10*time.Second)
	b, err := w.next(hctx)
	done()
	if err != nil {
		return
	}
	var h struct{ Eph []byte }
	if json.Unmarshal(b, &h) != nil {
		return
	}
	theirs, err := ecdh.X25519().NewPublicKey(h.Eph)
	if err != nil {
		return
	}
	mine, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return
	}
	static, err1 := t.id.dh().ECDH(theirs)
	oneTime, err2 := mine.ECDH(theirs)
	if err1 != nil || err2 != nil {
		return
	}
	w.open, w.seal, err = tunnelKeys(static, oneTime, t.id.dh().PublicKey().Bytes(), h.Eph, mine.PublicKey().Bytes())
	if err != nil {
		return
	}
	welcome, _ := json.Marshal(map[string][]byte{"eph": mine.PublicKey().Bytes()})
	if w.frame(frameData, welcome) != nil {
		return
	}
	t.sv.talk(w.ctx, w, nil)
}

// tunnelWire is one connection of an app, through the relay.
type tunnelWire struct {
	relay  *websocket.Conn
	ch     uint32
	ctx    context.Context
	cancel context.CancelFunc
	in     chan []byte
	open   *sealer // read by talk's one reader

	mu     sync.Mutex
	queued int

	wmu    sync.Mutex // sealing and sending go in the same order
	seal   *sealer
	closed bool
}

func (w *tunnelWire) next(ctx context.Context) ([]byte, error) {
	select {
	case b := <-w.in:
		w.mu.Lock()
		w.queued -= len(b)
		w.mu.Unlock()
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-w.ctx.Done():
		return nil, w.ctx.Err()
	}
}

// frame isn't cut short when one app goes: a write cut in the middle ends the connection of all.
func (w *tunnelWire) frame(kind byte, payload []byte) error {
	ctx, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	f := make([]byte, 5, 5+len(payload))
	binary.BigEndian.PutUint32(f, w.ch)
	f[4] = kind
	return w.relay.Write(ctx, websocket.MessageBinary, append(f, payload...))
}

func (w *tunnelWire) read(ctx context.Context) (bool, []byte, error) {
	b, err := w.next(ctx)
	if err != nil {
		return false, nil, err
	}
	if b, err = w.open.open(b); err != nil || len(b) == 0 {
		w.cancel()
		return false, nil, errors.New("a damaged message")
	}
	return b[0] == 1, b[1:], nil
}

func (w *tunnelWire) write(_ context.Context, b []byte) error {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	if w.closed {
		return errors.New("closed")
	}
	if err := w.ctx.Err(); err != nil {
		return err
	}
	return w.frame(frameData, w.seal.seal(append([]byte{0}, b...)))
}

// ping: the relay looks after the app's connection, and says when it's gone.
func (w *tunnelWire) ping(context.Context) error { return w.ctx.Err() }

func (w *tunnelWire) close(string) {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	if !w.closed {
		w.closed = true
		w.frame(frameClose, nil)
		w.cancel()
	}
}
