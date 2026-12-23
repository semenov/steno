package main

import (
	"encoding/binary"
	"testing"
)

func tone(bytes, level int) []byte {
	b := make([]byte, bytes)
	for i := 0; i+1 < bytes; i += 2 {
		v := level
		if i/2%20 < 10 {
			v = -level
		}
		binary.LittleEndian.PutUint16(b[i:], uint16(int16(v)))
	}
	return b
}

// A TV before, between and after what's said is left out; the edges of the speech are not.
func TestVoiceGate(t *testing.T) {
	const sec = bytesPerSec
	gate := func() *voiceGate { return newVoiceGate(gateLevel) }
	tv, voice := func(s float64) []byte { return tone(int(s*sec), 40) }, func(s float64) []byte { return tone(int(s*sec), 1000) }
	var pcm []byte
	for _, p := range [][]byte{tv(3), voice(1), tv(0.5), voice(1), tv(4), voice(1), tv(2)} {
		pcm = append(pcm, p...)
	}
	for _, step := range []int{sec * 15 / 100, 777 * 2} {
		g, n := gate(), 0
		for end := step; end < len(pcm); end += step {
			n += len(g.pass(pcm[:end], false))
		}
		// 0.3 + 1 + 0.5 + 1 + 0.8 and 1 of silence, then 0.3 + 1 + 0.8 and 1
		if want := sec * 77 / 10; n != want {
			t.Fatalf("step %d: %.2f s, want %.2f", step, float64(n)/sec, float64(want)/sec)
		}
	}
	// Stop: nothing to wait for
	if n, want := len(gate().pass(pcm, true)), sec*57/10; n != want {
		t.Fatalf("%.2f s, want %.2f", float64(n)/sec, float64(want)/sec)
	}
	// the click of the button lets nothing in; a voice from the start goes whole
	if n := len(gate().pass(append(voice(0.1), tv(2)...), false)); n != 0 {
		t.Fatal(n)
	}
	if n := len(gate().pass(voice(1), false)); n != sec {
		t.Fatal(n)
	}
	quiet := tv(2) // nobody loud at all: at Stop everything goes
	g := gate()
	if n := len(g.pass(quiet, false)); n != 0 {
		t.Fatal(n)
	}
	if n := len(g.pass(quiet, true)); n != len(quiet) {
		t.Fatal(n)
	}
}
