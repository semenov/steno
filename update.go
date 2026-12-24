package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// releases is where tools/release.sh's files are published.
var releases = "https://github.com/semenov/steno/releases/latest/download"

type release struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

func releasesURL() string {
	if u := os.Getenv("STENO_RELEASES"); u != "" && scratch() {
		return u
	}
	return releases
}

func latestRelease() (l release, err error) {
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Get(releasesURL() + "/latest.json")
	if err != nil {
		return l, coded("offline", "Couldn't ask for the latest version: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return l, coded("offline", "Couldn't ask for the latest version: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil || json.Unmarshal(b, &l) != nil || l.Version == "" {
		return l, coded("offline", "The answer about the latest version makes no sense")
	}
	return l, nil
}

// newer compares versions like 0.10.2.
func newer(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(x), len(y)) {
		n := func(s []string) int {
			if i >= len(s) {
				return 0
			}
			v, _ := strconv.Atoi(s[i])
			return v
		}
		if n(x) != n(y) {
			return n(x) > n(y)
		}
	}
	return false
}

// updateCommand brings the latest program and has it do its own setup, which also renews the
// model and its Python when they've changed.
func updateCommand(r *reporter, onlyCheck bool) error {
	if strings.HasPrefix(version, "dev") {
		return coded("dev", "This steno is built from its sources: make install")
	}
	l, err := latestRelease()
	if err != nil {
		return err
	}
	is := newer(l.Version, version)
	if onlyCheck || !is {
		if r.json {
			r.event("done", map[string]any{"version": version, "latest": l.Version, "newer": is})
		}
		if is {
			r.say("There is steno %s, this is %s: steno update", l.Version, version)
		} else {
			r.say("steno %s is the latest.", version)
		}
		return nil
	}
	unlock, err := lockSetup()
	if err != nil {
		return err
	}
	r.say("Updating steno %s to %s", version, l.Version)
	program, err := fetchProgram(l)
	unlock() // the new one takes it
	if err != nil {
		return err
	}
	args := []string{program, "setup"}
	if r.json {
		args = append(args, "--json")
	}
	return syscall.Exec(program, args, os.Environ())
}

func fetchProgram(l release) (string, error) {
	if err := os.MkdirAll(downloadsDir(), 0o700); err != nil {
		return "", err
	}
	f := runtimeFile{Name: "steno " + l.Version, URL: l.URL, Size: l.Size, SHA256: l.SHA256}
	var got atomic.Int64
	if err := f.fetch(context.Background(), &got); err != nil {
		return "", err
	}
	z, err := zip.OpenReader(f.path())
	if err != nil {
		return "", err
	}
	defer z.Close()
	in, err := z.Open("steno")
	if err != nil {
		return "", err
	}
	defer in.Close()
	// Under a new name each time: macOS remembers a program's signature by its file.
	dir, err := os.MkdirTemp(downloadsDir(), "steno-")
	if err != nil {
		return "", err
	}
	_, err = put(dir, "steno", 0o755, in)
	return filepath.Join(dir, "steno"), err
}
