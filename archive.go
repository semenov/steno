package main

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// The recordings of the apps where the user turned it on (`steno app keep <name> on`):
// recordings/<app>/<day>/<time>-<id>.wav, the whole audio as it came, and a .json beside it. About
// 2 MB a minute; nothing deletes them.

type recordingInfo struct {
	Time    time.Time `json:"time"` // when it ended
	App     string    `json:"app"`
	Model   string    `json:"model"`
	Seconds float64   `json:"seconds"`
	Text    string    `json:"text"`
	Dropped bool      `json:"dropped,omitempty"` // the app didn't want it any more
	Error   string    `json:"error,omitempty"`
}

// keepRecording is called with the session's lock held.
func keepRecording(dir string, s *session) error {
	now := time.Now()
	dir = filepath.Join(dir, s.app, now.Format("2006-01-02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	base := filepath.Join(dir, now.Format("15-04-05")+"-"+s.id[:8])
	pcm := s.pcm[:len(s.pcm)&^1]
	if err := writeWAV(base+".wav", pcm); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(recordingInfo{Time: now, App: s.app, Model: gigaModel, Seconds: float64(len(pcm)) / bytesPerSec,
		Text: s.text, Dropped: s.dropped, Error: s.fail}, "", "  ")
	return os.WriteFile(base+".json", append(b, '\n'), 0o600)
}

func writeWAV(path string, pcm []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(wavHeader(len(pcm)))
	if err == nil {
		_, err = f.Write(pcm)
	}
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

func wavHeader(n int) []byte {
	h := make([]byte, 44)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+n))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 1)
	binary.LittleEndian.PutUint32(h[24:], sampleRate)
	binary.LittleEndian.PutUint32(h[28:], bytesPerSec)
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(n))
	return h
}
