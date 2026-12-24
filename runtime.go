package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The runtime: a Python of its own, the packages and the model, in gigaam/ of the state folder.
// runtime/runtime.json (tools/runtime-lock.py) names every file with its size and SHA-256, so
// steno needs no uv, git or Homebrew, knows the progress in bytes, and goes on where it stopped.

//go:embed runtime
var runtimeFS embed.FS

type runtimeFile struct {
	Kind     string `json:"kind"` // python, wheel, model
	Name     string `json:"name"`
	URL      string `json:"url"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Unpacked int64  `json:"unpacked"`
}

type manifest struct {
	ID    string        `json:"id"`
	MacOS int           `json:"macos"` // the oldest it runs on: PyTorch's
	Files []runtimeFile `json:"files"`
}

func theRuntime() (m manifest) {
	b, err := runtimeFS.ReadFile("runtime/runtime.json")
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		panic(err)
	}
	// Tests have small files of their own.
	if p := os.Getenv("STENO_RUNTIME"); p != "" && scratch() {
		m = manifest{}
		if b, err := os.ReadFile(p); err != nil || json.Unmarshal(b, &m) != nil {
			panic("STENO_RUNTIME")
		}
	}
	return m
}

func (m manifest) download() (n int64) {
	for _, f := range m.Files {
		n += f.Size
	}
	return n
}

// unpacked is what the runtime takes on the disk; the model's part of it is the download itself.
func (m manifest) unpacked() (n, model int64) {
	for _, f := range m.Files {
		n += f.Unpacked
		if f.Kind == "model" {
			model += f.Unpacked
		}
	}
	return n, model
}

func downloadsDir() string { return filepath.Join(stateDir(), "downloads") }

func (f runtimeFile) path() string { return filepath.Join(downloadsDir(), f.SHA256) }

// have is how much of a file is here, whole or in part.
func (f runtimeFile) have() int64 {
	for _, p := range []string{f.path(), f.path() + ".part"} {
		if st, err := os.Stat(p); err == nil {
			return min(st.Size(), f.Size)
		}
	}
	return 0
}

func (m manifest) have() (n int64) {
	for _, f := range m.Files {
		n += f.have()
	}
	return n
}

const runtimeMark = "runtime.json" // {"id": ...}, written last

// runtimeID says which runtime is in a folder: "" none, "by hand" one that setup didn't put there
// and so never touches.
func runtimeID(dir string) string {
	if !exists(gigaPython(dir)) {
		return ""
	}
	var m struct{ ID string }
	b, err := os.ReadFile(filepath.Join(dir, runtimeMark))
	if err != nil || json.Unmarshal(b, &m) != nil || m.ID == "" {
		return byHand
	}
	return m.ID
}

const byHand = "by hand"

// ---- downloading ----

const (
	downloadsAtOnce = 4
	downloadTries   = 5 // in a row without a byte
)

var (
	downloadStall = 30 * time.Second
	downloadPause = 2 * time.Second // before trying again; longer each time
)

var downloader = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true,
	ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 20 * time.Second}}

// fetchAll brings every file, some at once; progress hears how many bytes there are of all.
func (m manifest) fetchAll(ctx context.Context, progress func(done, total int64)) error {
	if err := os.MkdirAll(downloadsDir(), 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var got atomic.Int64
	todo := make(chan runtimeFile, len(m.Files))
	for _, f := range m.Files {
		got.Add(f.have())
		todo <- f
	}
	close(todo)
	var wg sync.WaitGroup
	var first error
	var once sync.Once
	for range downloadsAtOnce {
		wg.Go(func() {
			for f := range todo {
				if err := f.fetch(ctx, &got); err != nil {
					once.Do(func() { first = err; cancel() })
					return
				}
			}
		})
	}
	over := make(chan struct{})
	go func() { wg.Wait(); close(over) }()
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		progress(got.Load(), m.download())
		select {
		case <-over:
			progress(got.Load(), m.download())
			return first
		case <-t.C:
		}
	}
}

// fetch brings one file, going on with what there is; got is kept true to what's on the disk.
func (f runtimeFile) fetch(ctx context.Context, got *atomic.Int64) error {
	if exists(f.path()) {
		return nil
	}
	spoiled := false
	for tries := 0; ; {
		before := f.have()
		err := f.fetchOnce(ctx, got)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var c *codedError
		switch {
		case errors.Is(err, syscall.ENOSPC):
			return coded("disk", "The disk is full")
		case errors.As(err, &c) && c.code == "checksum" && !spoiled:
			spoiled = true // once more, from the start
			continue
		case errors.As(err, &c):
			return err
		}
		if f.have() > before {
			tries = 0
		}
		if tries++; tries >= downloadTries {
			return coded("offline", "Couldn't download %s: %v", f.Name, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(tries) * downloadPause):
		}
	}
}

func (f runtimeFile) fetchOnce(ctx context.Context, got *atomic.Int64) error {
	out, err := os.OpenFile(f.path()+".part", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	h := sha256.New()
	have, err := io.Copy(h, out)
	if err != nil {
		return err
	}
	again := func() error { // nothing of it is any good
		got.Add(-min(have, f.Size))
		have = 0
		h.Reset()
		if err := out.Truncate(0); err != nil {
			return err
		}
		_, err := out.Seek(0, io.SeekStart)
		return err
	}
	if have > f.Size {
		if err := again(); err != nil {
			return err
		}
	}
	if have < f.Size {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, "GET", f.URL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept-Encoding", "identity")
		if have > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
		}
		resp, err := downloader.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		switch {
		case resp.StatusCode == 200 && have > 0: // it doesn't do parts
			if err := again(); err != nil {
				return err
			}
		case resp.StatusCode != 200 && resp.StatusCode != 206:
			return errors.New("the server said " + resp.Status)
		}
		stall := time.AfterFunc(downloadStall, cancel)
		defer stall.Stop()
		buf := make([]byte, 256<<10)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				stall.Reset(downloadStall)
				if have+int64(n) > f.Size {
					again()
					return coded("checksum", "%s isn't the file it should be", f.Name)
				}
				if _, err := out.Write(buf[:n]); err != nil {
					return err
				}
				h.Write(buf[:n])
				have += int64(n)
				got.Add(int64(n))
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return rerr
			}
		}
		if have < f.Size {
			return errors.New("the connection was cut")
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		again()
		return coded("checksum", "%s isn't the file it should be", f.Name)
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(f.path()+".part", f.path())
}

// ---- unpacking ----

// Not needed to recognize speech, some 80 MB.
var leftOut = []string{"torch/include/", "torch/share/", "include/", "share/", "lib/python3.12/site-packages/pip"}

func isLeftOut(name string) bool {
	for _, p := range leftOut {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// unpackAll makes a whole new folder of what was downloaded, beside the one in use.
func (m manifest) unpackAll(ctx context.Context, dir string, progress func(done, total int64)) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	venv := filepath.Join(dir, "venv")
	packages := filepath.Join(venv, "lib", "python3.12", "site-packages")
	models := filepath.Join(dir, "models")
	for _, d := range []string{packages, models} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	var done int64
	total, _ := m.unpacked()
	last := time.Time{}
	tell := func(n int64) error {
		done += n
		if time.Since(last) > 300*time.Millisecond {
			last = time.Now()
			progress(done, total)
		}
		return ctx.Err()
	}
	for _, f := range m.Files {
		var err error
		switch f.Kind {
		case "python":
			err = untar(f.path(), venv, tell)
		case "wheel":
			err = unwheel(f.path(), packages, tell)
		case "model": // the same file under two names: no copy
			if err = os.Link(f.path(), filepath.Join(models, f.Name)); err == nil {
				err = tell(f.Unpacked)
			}
		default:
			err = errors.New("unknown kind " + f.Kind)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	own, _ := runtimeFS.ReadDir("runtime")
	for _, e := range own { // the two that nobody has as a wheel
		b, err := runtimeFS.ReadFile("runtime/" + e.Name())
		if err != nil {
			return err
		}
		if strings.HasSuffix(e.Name(), ".txt") { // a license its wheel lacks
			if _, err := put(packages, e.Name(), 0o644, bytes.NewReader(b)); err != nil {
				return err
			}
		}
		if !strings.HasSuffix(e.Name(), ".whl") {
			continue
		}
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err == nil {
			err = unzip(z, packages, tell)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", e.Name(), err)
		}
	}
	progress(total, total)
	return nil
}

func put(dir, name string, mode os.FileMode, r io.Reader) (int64, error) {
	if !filepath.IsLocal(name) {
		return 0, errors.New("a bad path in the archive: " + name)
	}
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm()|0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return n, err
}

// untar: Python's archive, everything of it under python/.
func untar(path, dir string, tell func(int64) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	for t := tar.NewReader(gz); ; {
		h, err := t.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(h.Name, "python/")
		if isLeftOut(name) {
			continue
		}
		var n int64
		switch h.Typeflag {
		case tar.TypeReg:
			n, err = put(dir, name, os.FileMode(h.Mode), t)
		case tar.TypeSymlink:
			if filepath.IsAbs(h.Linkname) || !filepath.IsLocal(name) || !filepath.IsLocal(filepath.Join(filepath.Dir(name), h.Linkname)) {
				return errors.New("a bad link in the archive: " + name)
			}
			if err = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err == nil {
				err = os.Symlink(h.Linkname, filepath.Join(dir, name))
			}
		}
		if err == nil {
			err = tell(n)
		}
		if err != nil {
			return err
		}
	}
}

func unwheel(path, dir string, tell func(int64) error) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	return unzip(&z.Reader, dir, tell)
}

// unzip puts a wheel in its place. Of its "<name>.data" only the modules are wanted: the rest is
// commands, headers and manuals.
func unzip(z *zip.Reader, dir string, tell func(int64) error) error {
	for _, e := range z.File {
		name := e.Name
		if top, rest, ok := strings.Cut(name, "/"); ok && strings.HasSuffix(top, ".data") {
			kind, inner, _ := strings.Cut(rest, "/")
			if kind != "purelib" && kind != "platlib" {
				continue
			}
			name = inner
		}
		if strings.HasSuffix(e.Name, "/") || name == "" || isLeftOut(name) {
			continue
		}
		r, err := e.Open()
		if err != nil {
			return err
		}
		n, err := put(dir, name, e.Mode(), r)
		r.Close()
		if err == nil {
			err = tell(n)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// try has the new runtime load the model and read a little silence, as giga.py does at its start.
// Python's compiled files are written now, so later starts are quick.
func tryRuntime(ctx context.Context, dir string) error {
	script := filepath.Join(dir, "giga.py")
	if err := os.WriteFile(script, []byte(gigaScript), 0o600); err != nil {
		return err
	}
	defer os.Remove(script)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, gigaPython(dir), "-I", "-u", script, filepath.Join(dir, "models"))
	cmd.Dir = dir
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run() // its input is empty: it ends when it's ready
	if ctx.Err() == context.Canceled {
		return ctx.Err()
	}
	if err != nil || !bytes.Contains(out.Bytes(), []byte(`"ready"`)) {
		said := strings.TrimSpace(errs.String())
		if len(said) > 600 {
			said = "..." + said[len(said)-600:]
		}
		return coded("model", "The model didn't start on this Mac: %v %s", err, said)
	}
	return nil
}
