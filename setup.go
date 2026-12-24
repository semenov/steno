package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Installing on any Mac with one command, and its reverse; docs/install.md has the commands as an
// app sees them. All of it can be run again at any time: what's done already isn't done twice.

// version is set when a release is built (tools/release.sh).
var version = "dev"

// Everything steno puts into its state folder. `remove` deletes these and nothing else.
var stateNames = []string{"apps.json", "apps.json.lock", "apps.json.new", "config.json", "identity.json", "giga.log", "giga.py",
	"gigaam", "gigaam.new", "gigaam.old", "downloads", "recordings", "tmp", "bin", "steno.log", "setup.lock"}

// lockSetup keeps two installations from going on at once.
func lockSetup() (unlock func(), err error) {
	if err := os.MkdirAll(stateDir(), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(stateDir(), "setup.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for range 5 { // `steno status` holds it for a moment
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			return func() { f.Close() }, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	f.Close()
	return nil, coded("busy", "steno is being installed, updated or removed already")
}

func settingUp() bool {
	f, err := os.Open(filepath.Join(stateDir(), "setup.lock"))
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil
}

// ---- check ----

func checkCommand(r *reporter) error {
	rep := checkMac(theRuntime())
	if r.json {
		b, _ := json.Marshal(rep)
		fmt.Fprintln(r.out, string(b))
		if !rep.OK {
			return errReported
		}
		return nil
	}
	r.say("This Mac:   %s, macOS %s, %d GB of memory, %s free", rep.Mac.Chip, rep.Mac.MacOS, rep.Mac.Memory>>30, megabytes(rep.Mac.DiskFree))
	r.say("Download:   %s", megabytes(rep.Needs.Download))
	r.say("Disk:       %s, and %s free while installing", megabytes(rep.Needs.Disk), megabytes(rep.Needs.DiskMeanwhile))
	r.say("Memory:     %s at rest, %s while recognizing", megabytes(rep.Needs.MemoryIdle), megabytes(rep.Needs.MemoryWorking))
	if !rep.OK {
		var all []string
		for _, p := range rep.Problems {
			all = append(all, p.Error)
		}
		return errors.New(strings.Join(all, "\n"))
	}
	r.say("steno can be installed: steno setup")
	return nil
}

// ---- setup ----

func setupCommand(r *reporter, app, keyFile string) error {
	if (app == "") != (keyFile == "") {
		return coded("usage", "--app and --key-file go together")
	}
	if app != "" && !appName.MatchString(app) {
		return coded("usage", badName)
	}
	unlock, err := lockSetup()
	if err != nil {
		return err
	}
	defer unlock()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	err = setup(ctx, r, app, keyFile)
	if ctx.Err() != nil {
		return coded("interrupted", "Interrupted. The same command goes on from here")
	}
	return err
}

func setup(ctx context.Context, r *reporter, app, keyFile string) error {
	m := theRuntime()
	r.step("check")
	if rep := checkMac(m); !rep.OK {
		return coded(rep.Problems[0].Code, "%s", rep.Problems[0].Error)
	}
	if v, there := askService(); there && v == "" {
		return coded("port", "Another program has port %s, which steno needs", port())
	}

	fresh := filepath.Join(stateDir(), "gigaam.new")
	id := runtimeID(ownGiga())
	renew := id != m.ID && id != byHand
	if renew {
		if runtimeID(fresh) != m.ID { // else it's ready, only not put in place
			r.step("download")
			if err := m.fetchAll(ctx, r.progress("download")); err != nil {
				return err
			}
			r.step("unpack")
			if err := m.unpackAll(ctx, fresh, r.progress("unpack")); err != nil {
				return err
			}
			r.step("try")
			if err := tryRuntime(ctx, fresh); err != nil {
				return err
			}
			b, _ := json.Marshal(map[string]string{"id": m.ID})
			if err := os.WriteFile(filepath.Join(fresh, runtimeMark), append(b, '\n'), 0o600); err != nil {
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	r.step("service")
	if app != "" {
		if err := (appList{filepath.Join(stateDir(), "apps.json")}).ensure(app, keyFile); err != nil {
			return err
		}
	}
	// Somebody new gives the memory back soon after dictating; without the setting it's 3 hours.
	if !exists(filepath.Join(stateDir(), "config.json")) {
		if err := (config{IdleMinutes: 15}).save(stateDir()); err != nil {
			return err
		}
	}
	program, err := placeProgram()
	if err != nil {
		return err
	}
	if v, _ := askService(); renew || program || v != version || !agentCurrent() {
		if err := stopAgent(); err != nil {
			return err
		}
		if renew {
			if err := swapRuntime(fresh); err != nil {
				startAgent() // with what there was
				return err
			}
		}
		if err := startAgent(); err != nil {
			return err
		}
	}
	os.RemoveAll(downloadsDir())
	os.RemoveAll(filepath.Join(stateDir(), "gigaam.old"))

	if r.json {
		r.event("done", map[string]any{"version": version, "program": binPath(), "url": "http://127.0.0.1:" + port()})
	}
	r.say("steno %s is installed and running.", version)
	if app != "" {
		r.say("The key of %s is in %s", app, keyFile)
	}
	return nil
}

func swapRuntime(fresh string) error {
	old := filepath.Join(stateDir(), "gigaam.old")
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if err := os.Rename(ownGiga(), old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(fresh, ownGiga()); err != nil {
		os.Rename(old, ownGiga())
		return err
	}
	return nil
}

// placeProgram copies this program to where the service runs it from, and says if it's another
// one than was there. Renamed over it: a running one keeps its copy.
func placeProgram() (changed bool, err error) {
	self, err := os.Executable()
	if err != nil {
		return false, err
	}
	to := binPath()
	a, err := os.Stat(self)
	if err != nil {
		return false, err
	}
	if b, err := os.Stat(to); err == nil && os.SameFile(a, b) {
		return false, nil
	}
	in, err := os.ReadFile(self)
	if err != nil {
		return false, err
	}
	if there, err := os.ReadFile(to); err == nil && string(there) == string(in) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return false, err
	}
	if err := os.WriteFile(to+".new", in, 0o755); err != nil {
		return false, err
	}
	return true, os.Rename(to+".new", to)
}

// ---- the service, launchd's ----

func plist() string {
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
	more := ""
	if scratch() {
		for _, name := range []string{"STENO_STATE", "STENO_PORT"} {
			more += "<key>" + name + "</key><string>" + esc(map[string]string{"STENO_STATE": stateDir(), "STENO_PORT": port()}[name]) + "</string>"
		}
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array><string>%s</string><string>serve</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ProcessType</key><string>Interactive</string>
  <key>EnvironmentVariables</key><dict><key>PATH</key><string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>%s</dict>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, agentLabel(), esc(binPath()), more, esc(logPath()), esc(logPath()))
}

func agentCurrent() bool {
	b, err := os.ReadFile(agentPath())
	return err == nil && string(b) == plist()
}

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func agentLoaded() bool {
	return exec.Command("launchctl", "print", domain()+"/"+agentLabel()).Run() == nil
}

func stopAgent() error {
	exec.Command("launchctl", "bootout", domain()+"/"+agentLabel()).Run()
	for range 100 { // it says it's gone before it is
		if !agentLoaded() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return coded("service", "The service doesn't stop")
}

// startAgent writes the plist, starts the service and waits till it answers.
func startAgent() error {
	if err := os.MkdirAll(filepath.Dir(agentPath()), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(logPath()), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(agentPath(), []byte(plist()), 0o644); err != nil {
		return err
	}
	var out []byte
	var err error
	for range 5 { // right after a bootout it may say "Input/output error"
		if out, err = exec.Command("launchctl", "bootstrap", domain(), agentPath()).CombinedOutput(); err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		return coded("service", "launchctl: %v %s", err, strings.TrimSpace(string(out)))
	}
	for range 150 {
		if v, _ := askService(); v != "" {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return coded("service", "The service didn't start; its log: %s", logPath())
}

const oldVersion = "before 0.1" // one that doesn't say

// askService: which steno answers on the port; "" with there: something else does.
func askService() (v string, there bool) {
	addr := "127.0.0.1:" + port()
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return "", false
	}
	c.Close()
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get("http://" + addr + "/v1/version")
	if err != nil {
		return "", true
	}
	defer resp.Body.Close()
	var a struct{ Steno string }
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if json.Unmarshal(b, &a) == nil && a.Steno != "" {
		return a.Steno, true
	}
	if agentLoaded() {
		return oldVersion, true
	}
	return "", true
}

// ---- status ----

type statusReport struct {
	Installed  bool     `json:"installed"`
	Running    bool     `json:"running"`
	SettingUp  bool     `json:"setting_up"`
	Version    string   `json:"version"`
	Serving    string   `json:"running_version,omitempty"`
	Runtime    string   `json:"runtime"`
	Outdated   bool     `json:"runtime_outdated"`
	Downloaded int64    `json:"downloaded,omitempty"` // of an installation that stopped halfway
	Disk       int64    `json:"disk"`
	Apps       []string `json:"apps"`
	Program    string   `json:"program"`
	URL        string   `json:"url"`
	Log        string   `json:"log"`
}

func status() (s statusReport) {
	m := theRuntime()
	s.Runtime = runtimeID(ownGiga())
	s.Installed = s.Runtime != "" && exists(binPath()) && exists(agentPath())
	s.Outdated = s.Runtime != "" && s.Runtime != byHand && s.Runtime != m.ID
	s.Serving, _ = askService()
	s.Running = s.Serving != ""
	s.SettingUp = settingUp()
	s.Version = version
	s.Downloaded = m.have()
	s.Disk = diskUsed()
	s.Program, s.URL, s.Log = binPath(), "http://127.0.0.1:"+port(), logPath()
	s.Apps = []string{}
	apps, _ := appList{filepath.Join(stateDir(), "apps.json")}.all()
	for _, a := range apps {
		s.Apps = append(s.Apps, a.Name)
	}
	return s
}

func statusCommand(r *reporter) error {
	s := status()
	if r.json {
		b, _ := json.Marshal(s)
		fmt.Fprintln(r.out, string(b))
		return nil
	}
	yes := map[bool]string{true: "yes", false: "no"}
	r.say("installed:  %s\nrunning:    %s %s\nversion:    %s\nmodel:      %s\ndisk:       %s\napps:       %s\nlog:        %s",
		yes[s.Installed], yes[s.Running], s.Serving, s.Version, s.Runtime, megabytes(s.Disk), strings.Join(s.Apps, ", "), s.Log)
	if s.SettingUp {
		r.say("It's being installed, updated or removed right now")
	}
	return nil
}

// ---- remove ----

func removeCommand(r *reporter, yes bool) error {
	if !yes {
		return coded("confirm", "This deletes the service, the model, all apps' keys and any kept recordings (%s, %s). To do it: steno remove --yes",
			stateDir(), megabytes(diskUsed()))
	}
	unlock, err := lockSetup()
	if err != nil {
		return err
	}
	defer unlock()
	freed := diskUsed()
	if err := stopAgent(); err != nil {
		return err
	}
	gone := []string{agentPath(), logPath(), binPath()}
	for _, name := range stateNames {
		gone = append(gone, filepath.Join(stateDir(), name))
	}
	for _, p := range gone {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	os.Remove(stateDir()) // only if nothing of others' is in it
	if r.json {
		r.event("done", map[string]any{"freed": freed})
	}
	r.say("steno is removed, %s freed.", megabytes(freed))
	return nil
}
