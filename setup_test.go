package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// files is a server of downloads, which can cut a file short, ignore Range or give wrong bytes.
type files struct {
	mu     sync.Mutex
	byName map[string][]byte
	cut    map[string]int // how many bytes at most in an answer, for so many answers
	cuts   int
	whole  bool // knows no Range
	ranges []string
	sent   int
}

func (s *files) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.byName[r.URL.Path[1:]]
	if !ok {
		w.WriteHeader(404)
		return
	}
	code := 200
	if rg := r.Header.Get("Range"); rg != "" {
		s.ranges = append(s.ranges, rg)
		if !s.whole {
			from, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
			b, code = b[from:], 206
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(code)
	if most := s.cut[r.URL.Path[1:]]; most > 0 && most < len(b) && s.cuts > 0 {
		s.cuts--
		b = b[:most]
	}
	n, _ := w.Write(b)
	s.sent += n
}

func tarOf(t *testing.T, entries ...[2]string) []byte {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e[0], Mode: 0o755, Size: int64(len(e[1])), Typeflag: tar.TypeReg}
		if to, ok := strings.CutPrefix(e[1], "-> "); ok {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, to, 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			w.Write([]byte(e[1]))
		}
	}
	w.Close()
	gz.Close()
	return b.Bytes()
}

func zipOf(entries ...[2]string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, e := range entries {
		w, _ := z.Create(e[0])
		w.Write([]byte(e[1]))
	}
	z.Close()
	return b.Bytes()
}

// smallRuntime is one like the real one, with the model's stand-in as its Python.
func smallRuntime(t *testing.T) (*files, manifest) {
	t.Setenv("STENO_STATE", t.TempDir())
	downloadStall, downloadPause = time.Second, time.Millisecond
	fake, _ := os.ReadFile("testdata/fake-giga.py")
	s := &files{cut: map[string]int{}, byName: map[string][]byte{
		"python": tarOf(t, [2]string{"python/bin/python3.12", string(fake)}, [2]string{"python/bin/python", "-> python3.12"},
			[2]string{"python/share/man/x", "no"}, [2]string{"python/lib/python3.12/site-packages/pip/x.py", "no"}),
		"torch": zipOf([2]string{"torch/__init__.py", "yes"}, [2]string{"torch/include/x.h", "no"},
			[2]string{"torch-1.data/purelib/more.py", "yes"}, [2]string{"torch-1.data/scripts/x", "no"}),
		"v4_rnnt.ckpt": bytes.Repeat([]byte("model"), 200_000),
	}}
	sv := httptest.NewServer(s)
	t.Cleanup(sv.Close)
	m := manifest{ID: "one", MacOS: 14}
	for _, f := range [][2]string{{"python", "python"}, {"wheel", "torch"}, {"model", "v4_rnnt.ckpt"}} {
		b := s.byName[f[1]]
		h := sha256.Sum256(b)
		m.Files = append(m.Files, runtimeFile{Kind: f[0], Name: f[1], URL: sv.URL + "/" + f[1], Size: int64(len(b)), SHA256: hex.EncodeToString(h[:]), Unpacked: int64(len(b))})
	}
	return s, m
}

func TestRuntime(t *testing.T) {
	s, m := smallRuntime(t)
	s.cut["v4_rnnt.ckpt"], s.cuts = 100_000, 7 // more often than it'd try without getting on
	var last, total int64
	if err := m.fetchAll(context.Background(), func(d, all int64) {
		if d < last || d > all {
			t.Errorf("progress went from %d to %d of %d", last, d, all)
		}
		last, total = d, all
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // the last answer's end
	s.mu.Lock()
	defer s.mu.Unlock()
	if last != total || total != m.download() || m.have() != total || len(s.ranges) != 7 {
		t.Fatal(last, total, m.have(), s.ranges)
	}
	if s.sent != int(total) {
		t.Fatalf("%d bytes came for %d", s.sent, total)
	}
	dir := filepath.Join(stateDir(), "gigaam.new")
	if err := m.unpackAll(context.Background(), dir, func(d, all int64) {}); err != nil {
		t.Fatal(err)
	}
	packages := filepath.Join(dir, "venv/lib/python3.12/site-packages")
	for _, p := range []string{"torch/__init__.py", "more.py", "gigaam/streaming.py", "antlr4/__init__.py", "antlr4-LICENSE.txt"} {
		if !exists(filepath.Join(packages, p)) {
			t.Error("no", p)
		}
	}
	for _, p := range []string{"torch/include", "torch-1.data", "x", "pip", "../../../share"} {
		if exists(filepath.Join(packages, p)) {
			t.Error("there is", p)
		}
	}
	if err := tryRuntime(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if runtimeID(dir) != byHand { // no mark yet
		t.Fatal(runtimeID(dir))
	}
	os.WriteFile(filepath.Join(dir, "venv/bin/python3.12"), []byte("#!/bin/sh\necho broken >&2; exit 3\n"), 0o755)
	if err := tryRuntime(context.Background(), dir); codeOf(err) != "model" || !strings.Contains(err.Error(), "broken") {
		t.Fatal(err)
	}
}

func TestFetchGoesOn(t *testing.T) {
	s, m := smallRuntime(t)
	f := m.Files[2]
	os.MkdirAll(downloadsDir(), 0o700)
	quiet := func(int64, int64) {}
	part := func(b []byte) { os.Remove(f.path()); os.WriteFile(f.path()+".part", b, 0o600) }
	good := s.byName[f.Name]

	part(good[:300_000]) // of an installation stopped before
	if m.have() != 300_000 {
		t.Fatal(m.have())
	}
	if err := m.fetchAll(context.Background(), quiet); err != nil || !slices.Equal(s.ranges, []string{"bytes=300000-"}) {
		t.Fatal(err, s.ranges)
	}
	part(append([]byte("spoiled"), good[7:400_000]...)) // begins anew by itself
	if err := m.fetchAll(context.Background(), quiet); err != nil {
		t.Fatal(err)
	}
	s.whole = true
	part(good[:300_000])
	if err := m.fetchAll(context.Background(), quiet); err != nil || m.have() != m.download() {
		t.Fatal(err)
	}
	s.byName[f.Name] = bytes.Repeat([]byte("other"), 200_000)
	part(nil)
	if err := m.fetchAll(context.Background(), quiet); codeOf(err) != "checksum" {
		t.Fatal(err)
	}
	delete(s.byName, f.Name)
	part(nil)
	if err := m.fetchAll(context.Background(), quiet); codeOf(err) != "offline" {
		t.Fatal(err)
	}
	if codeOf(fmt.Errorf("torch: %w", syscall.ENOSPC)) != "disk" {
		t.Fatal("disk")
	}
}

func TestBadArchive(t *testing.T) {
	dir := t.TempDir()
	tell := func(int64) error { return nil }
	for _, e := range [][2]string{{"python/../../x", "x"}, {"python/a", "-> ../../x"}, {"python/b", "-> /etc"}} {
		p := filepath.Join(t.TempDir(), "t")
		os.WriteFile(p, tarOf(t, e), 0o600)
		if untar(p, dir, tell) == nil {
			t.Error(e, "was unpacked")
		}
	}
}

func TestJudge(t *testing.T) {
	m := manifest{MacOS: 14}
	good := func() (r macReport) {
		r.Mac.MacOS, r.Mac.Memory, r.Mac.DiskFree, r.Needs.DiskMeanwhile = "14.0", 8<<30, 2e9, 1e9
		return r
	}
	for _, c := range []struct {
		change func(*macReport)
		apple  bool
		codes  string
	}{
		{func(*macReport) {}, true, ""},
		{func(*macReport) {}, false, "intel"},
		{func(r *macReport) { r.Mac.MacOS = "13.7.1" }, true, "macos"},
		{func(r *macReport) { r.Mac.DiskFree = 5e8 }, true, "disk"},
		{func(r *macReport) { r.Mac.Memory = 4 << 30; r.Mac.MacOS = "12.1" }, false, "intel macos memory"},
	} {
		r := good()
		c.change(&r)
		r.judge(m, c.apple)
		var codes []string
		for _, p := range r.Problems {
			codes = append(codes, p.Code)
		}
		if strings.Join(codes, " ") != c.codes || r.OK != (c.codes == "") {
			t.Error(codes, "not", c.codes)
		}
	}
}

func TestKeyFile(t *testing.T) {
	l := appList{filepath.Join(t.TempDir(), "apps.json")}
	file := filepath.Join(t.TempDir(), "new", "steno.key")
	key := func() string { b, _ := os.ReadFile(file); return strings.TrimSpace(string(b)) }
	if err := l.ensure("hegemon", file); err != nil {
		t.Fatal(err)
	}
	first := key()
	if st, _ := os.Stat(file); st.Mode().Perm() != 0o600 || l.byHash(keyHash(first)) == nil {
		t.Fatal(st.Mode())
	}
	l.keep("hegemon", true)
	l.ensure("other", file+"2")
	if l.ensure("hegemon", file); key() != first {
		t.Fatal("a good key was changed")
	}
	os.WriteFile(file, []byte("lost"), 0o600)
	l.ensure("hegemon", file)
	apps, _ := l.all()
	if a := l.byHash(keyHash(key())); a == nil || !a.Keep || l.byHash(keyHash(first)) != nil || len(apps) != 2 {
		t.Fatal(apps)
	}
	if l.ensure("Bad Name", file) == nil {
		t.Fatal("a bad name")
	}
}

func TestOptions(t *testing.T) {
	known := map[string]bool{"json": false, "app": true}
	if o, err := options([]string{"--json", "--app=a", "--app", "b"}, known); err != nil || o["app"] != "b" {
		t.Fatal(o, err)
	}
	for _, bad := range [][]string{{"x"}, {"--app"}, {"--json=1"}, {"--other"}} {
		if _, err := options(bad, known); codeOf(err) != "usage" {
			t.Error(bad, err)
		}
	}
}

func TestReport(t *testing.T) {
	var b bytes.Buffer
	r := &reporter{json: true, out: &b}
	r.step("unpack")
	r.progress("unpack")(1, 2)
	if r.failed(coded("disk", "full")) != errReported {
		t.Fatal()
	}
	var got []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(l)
		}
		got = append(got, m)
	}
	if len(got) != 3 || got[0]["n"] != 3.0 || got[1]["done"] != 1.0 || got[2]["code"] != "disk" {
		t.Fatal(got)
	}
	if codeOf(errors.New("x")) != "failed" {
		t.Fatal()
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		is   bool
	}{{"0.10.0", "0.9.9", true}, {"0.1.0", "0.1.0", false}, {"0.1", "0.1.1", false}, {"1.0", "0.9.9", true}} {
		if newer(c.a, c.b) != c.is {
			t.Error(c)
		}
	}
}

// Nothing of a scratch steno's may be the real one's.
func TestApart(t *testing.T) {
	real := []string{stateDir(), agentPath(), binPath(), logPath(), agentLabel()}
	t.Setenv("STENO_STATE", t.TempDir())
	for i, p := range []string{stateDir(), agentPath(), binPath(), logPath(), agentLabel()} {
		if p == real[i] {
			t.Error(p)
		}
	}
	if !strings.Contains(plist(), "STENO_STATE") {
		t.Error("the service wouldn't know its state")
	}
}

func TestDecodeWithMac(t *testing.T) {
	const seconds = 2
	pcm := make([]byte, seconds*bytesPerSec)
	for i := range len(pcm) / 2 {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16((i%40-20)*500)))
	}
	head := make([]byte, 0, 44)
	head = fmt.Appendf(head, "RIFF")
	head = binary.LittleEndian.AppendUint32(head, uint32(36+len(pcm)))
	head = fmt.Appendf(head, "WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(16000), uint32(32000), uint16(2), uint16(16)} {
		head, _ = binary.Append(head, binary.LittleEndian, v)
	}
	head = fmt.Appendf(head, "data")
	head = binary.LittleEndian.AppendUint32(head, uint32(len(pcm)))
	wav := filepath.Join(t.TempDir(), "file-1")
	os.WriteFile(wav, append(head, pcm...), 0o600)
	got, err := decodeWithMac(context.Background(), wav)
	if err != nil || !bytes.Equal(got, pcm) {
		t.Fatal(err, len(got), len(pcm))
	}
	m4a := filepath.Join(t.TempDir(), "file-2")
	if out, err := exec.Command("/usr/bin/afconvert", "-f", "m4af", "-d", "aac", wav, m4a).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if got, err := decodeWithMac(context.Background(), m4a); err != nil || len(got) < len(pcm)*9/10 || len(got) > len(pcm)*11/10 {
		t.Fatal(err, len(got))
	}
	os.WriteFile(wav, []byte("not audio at all, sorry"), 0o600)
	if _, err := decodeWithMac(context.Background(), wav); err == nil {
		t.Fatal("that was no audio")
	}
	if left, _ := filepath.Glob(filepath.Dir(m4a) + "/*"); len(left) != 1 {
		t.Fatal(left)
	}
}
