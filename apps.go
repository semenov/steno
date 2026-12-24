package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// The apps that may use steno, in apps.json in the state folder: a key each, of which only the
// hash is kept. The `steno app` commands write the file and the running server reads it at every
// check, so a revoked key stops working at once.

type appInfo struct {
	Name    string    `json:"name"`
	KeyHash string    `json:"key_sha256"`
	Keep    bool      `json:"keep_recordings"` // off unless the user turned it on
	Added   time.Time `json:"added"`
}

type appList struct{ path string }

var appName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func (l appList) all() ([]appInfo, error) {
	b, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var apps []appInfo
	if err == nil {
		err = json.Unmarshal(b, &apps)
	}
	return apps, err
}

func (l appList) change(f func([]appInfo) ([]appInfo, error)) error {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(l.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	apps, err := l.all()
	if err != nil {
		return err
	}
	if apps, err = f(apps); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(apps, "", "  ")
	if err := os.WriteFile(l.path+".new", append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(l.path+".new", l.path)
}

func keyHash(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

const badName = "a name is small letters, digits and dashes, 40 at most"

func newKey() string {
	b := make([]byte, 32)
	rand.Read(b)
	return "steno_" + base64.RawURLEncoding.EncodeToString(b)
}

// ensure has the app's key in a file only its user can read. A good one that's there stays, so it
// can be asked for any number of times; else there's a new one, and the app's old one is no more.
func (l appList) ensure(name, file string) error {
	if !appName.MatchString(name) {
		return coded("usage", badName)
	}
	if b, err := os.ReadFile(file); err == nil {
		if a := l.byHash(keyHash(strings.TrimSpace(string(b)))); a != nil && a.Name == name {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	key := newKey()
	os.Remove(file + ".new")
	if err := os.WriteFile(file+".new", []byte(key+"\n"), 0o600); err != nil {
		return err
	}
	if err := l.change(func(apps []appInfo) ([]appInfo, error) {
		for i := range apps {
			if apps[i].Name == name {
				apps[i].KeyHash = keyHash(key)
				return apps, nil
			}
		}
		return append(apps, appInfo{Name: name, KeyHash: keyHash(key), Added: time.Now().Truncate(time.Second)}), nil
	}); err != nil {
		os.Remove(file + ".new")
		return err
	}
	return os.Rename(file+".new", file)
}

// add gives the new app's key, shown this once.
func (l appList) add(name string) (key string, err error) {
	if !appName.MatchString(name) {
		return "", errors.New(badName)
	}
	key = newKey()
	return key, l.change(func(apps []appInfo) ([]appInfo, error) {
		if slices.ContainsFunc(apps, func(a appInfo) bool { return a.Name == name }) {
			return nil, fmt.Errorf("there is %s already; revoke it first for a new key", name)
		}
		return append(apps, appInfo{Name: name, KeyHash: keyHash(key), Added: time.Now().Truncate(time.Second)}), nil
	})
}

func (l appList) revoke(name string) error {
	return l.change(func(apps []appInfo) ([]appInfo, error) {
		n := len(apps)
		if apps = slices.DeleteFunc(apps, func(a appInfo) bool { return a.Name == name }); len(apps) == n {
			return nil, fmt.Errorf("no app %s", name)
		}
		return apps, nil
	})
}

func (l appList) keep(name string, on bool) error {
	return l.change(func(apps []appInfo) ([]appInfo, error) {
		for i := range apps {
			if apps[i].Name == name {
				apps[i].Keep = on
				return apps, nil
			}
		}
		return nil, fmt.Errorf("no app %s", name)
	})
}

func (l appList) byHash(hash string) *appInfo {
	apps, _ := l.all()
	for _, a := range apps {
		if a.KeyHash == hash {
			return &a
		}
	}
	return nil
}
