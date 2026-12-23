package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// With the real model, on recordings (16 kHz mono .wav with a plain header), over the real protocol:
//
//	STENO_WAVS='<folder>/*.wav' STENO_OUT=out.json go test -run TestReal -v
//
// STENO_WAVS is a pattern, or paths a line each. They're streamed at the pace of speech, or
// STENO_SPEED times faster (0: at once), and STENO_OUT gets when each text came. STENO_BUSY=1 has
// the model read files all the while. STENO_FILES=1 sends them as whole files. Nothing is played
// or kept, and nothing leaves the Mac.

type realRun struct {
	Wav   string  `json:"wav"`
	Final string  `json:"final"`
	Wait  float64 `json:"wait"` // from the end to the final text
	Texts []struct {
		At   float64 `json:"at"`
		Text string  `json:"text"`
	} `json:"texts"`
}

func TestReal(t *testing.T) {
	list := os.Getenv("STENO_WAVS")
	if list == "" {
		t.Skip()
	}
	speed := 1.0
	if s := os.Getenv("STENO_SPEED"); s != "" {
		speed, _ = strconv.ParseFloat(s, 64)
	}
	wavs := strings.Split(list, "\n")
	if len(wavs) == 1 {
		wavs, _ = filepath.Glob(list)
	}
	dir := t.TempDir()
	e := newEngine()
	e.dir = dir
	f := serveWith(t, dir, e, "")
	if _, err := e.get(); err != nil {
		t.Fatal(err)
	}
	<-e.now.ready
	if os.Getenv("STENO_BUSY") != "" {
		stop, over := make(chan bool), make(chan bool)
		go func() {
			defer close(over)
			for n := 0; ; n++ {
				select {
				case <-stop:
					t.Logf("%d files read meanwhile", n)
					return
				default:
					file, _ := os.Open(wavs[n%len(wavs)])
					f.post(file, "")
					file.Close()
				}
			}
		}()
		defer func() { close(stop); <-over }()
	}
	var runs []realRun
	for _, w := range wavs {
		b, err := os.ReadFile(w)
		if err != nil {
			t.Fatal(err)
		}
		r := realRun{Wav: w}
		if os.Getenv("STENO_FILES") != "" {
			t0 := time.Now()
			file, _ := os.Open(w)
			st, a := f.post(file, "")
			file.Close()
			if st != 200 {
				t.Fatal(st, a)
			}
			r.Final, r.Wait = a["text"].(string), time.Since(t0).Seconds()
		} else {
			r = f.stream(r, b[44:], speed)
		}
		t.Logf("%s: %.2f s: %s", filepath.Base(w), r.Wait, r.Final)
		runs = append(runs, r)
	}
	if out := os.Getenv("STENO_OUT"); out != "" {
		b, _ := json.MarshalIndent(runs, "", " ")
		os.WriteFile(out, b, 0o600)
	}
}

func (f *fixture) stream(r realRun, pcm []byte, speed float64) realRun {
	c, _ := f.open(map[string]any{})
	const step = bytesPerSec * 15 / 100 // as Hegemon's app
	t0 := time.Now()
	ended := make(chan time.Time, 1)
	go func() {
		for at := 0; at < len(pcm); at += step {
			to := min(at+step, len(pcm))
			if speed > 0 {
				time.Sleep(time.Until(t0.Add(time.Duration(float64(to) / bytesPerSec / speed * 1e9))))
			}
			c.audio(pcm[at:to])
		}
		ended <- time.Now()
		c.send(map[string]bool{"end": true})
	}()
	for {
		a := c.read()
		if a.Error != "" {
			f.Fatal(a.Error)
		}
		if a.Text == nil {
			continue // it said how much it has
		}
		r.Texts = append(r.Texts, struct {
			At   float64 `json:"at"`
			Text string  `json:"text"`
		}{time.Since(t0).Seconds(), *a.Text})
		if a.Final {
			r.Final, r.Wait = *a.Text, time.Since(<-ended).Seconds()
			c.c.CloseNow()
			return r
		}
	}
}
