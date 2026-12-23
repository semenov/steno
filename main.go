// steno: speech recognition on this Mac for the user's own apps. CLAUDE.md says what and why.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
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

const usage = `steno: speech recognition on this Mac, for your own apps

  steno serve                    run the service, on 127.0.0.1:8190
  steno install | uninstall      run it in the background, from login on
  steno app add <name>           let an app in; prints its key and its link, once
  steno app list
  steno app revoke <name>        its key stops working at once
  steno app keep <name> on|off   keep its recordings on this Mac (off at first)
  steno relay [wss://... | off]  reach this Mac from outside through a relay (then restart steno)
`

const agentLabel = "ai.semenov.steno"

var homeDir, _ = os.UserHomeDir()

func appSupport(name string) string {
	return filepath.Join(homeDir, "Library", "Application Support", name)
}

// STENO_STATE and STENO_PORT are for scratch servers and tests.
func stateDir() string {
	if d := os.Getenv("STENO_STATE"); d != "" {
		return d
	}
	return appSupport("steno")
}

func port() string {
	if p := os.Getenv("STENO_PORT"); p != "" {
		return p
	}
	return "8190"
}

// installedGiga is the folder with GigaAM: this state's own, else the real steno's, else
// Hegemon's, which is only ever read.
func installedGiga() string {
	for _, d := range []string{filepath.Join(stateDir(), "gigaam"), filepath.Join(appSupport("steno"), "gigaam")} {
		if _, err := os.Stat(filepath.Join(d, "venv", "bin", "python")); err == nil {
			return d
		}
	}
	return filepath.Join(appSupport("hegemon"), "gigaam")
}

func newEngine() *engine {
	d := installedGiga()
	return &engine{python: filepath.Join(d, "venv", "bin", "python"), models: filepath.Join(d, "models"), dir: stateDir(), stall: gigaStall}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "steno:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	apps := appList{filepath.Join(stateDir(), "apps.json")}
	if len(args) > 0 && args[0] == "relay" {
		return relayCommand(args[1:])
	}
	switch strings.Join(args[:min(2, len(args))], " ") {
	case "serve":
		return serve()
	case "install":
		return install()
	case "uninstall":
		exec.Command("launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+agentLabel).Run()
		return os.Remove(agentPath())
	case "app list":
		list, err := apps.all()
		for _, a := range list {
			keep := ""
			if a.Keep {
				keep = "  recordings kept"
			}
			fmt.Printf("%-20s added %s%s\n", a.Name, a.Added.Format("2006-01-02"), keep)
		}
		return err
	case "app add":
		if len(args) == 3 {
			key, err := apps.add(args[2])
			if err != nil {
				return err
			}
			fmt.Println("on this Mac:     " + key)
			if c, err := loadConfig(stateDir()); err == nil && c.Relay != "" {
				id, err := loadIdentity(stateDir())
				if err != nil {
					return err
				}
				fmt.Println("from anywhere:   " + id.link(c.Relay, key))
			}
			return nil
		}
	case "app revoke":
		if len(args) == 3 {
			return apps.revoke(args[2])
		}
	case "app keep":
		if len(args) == 4 && (args[3] == "on" || args[3] == "off") {
			return apps.keep(args[2], args[3] == "on")
		}
	}
	return errors.New("usage\n\n" + usage)
}

func relayCommand(args []string) error {
	c, err := loadConfig(stateDir())
	if err != nil {
		return err
	}
	id, err := loadIdentity(stateDir())
	if err != nil {
		return err
	}
	if len(args) == 1 {
		if args[0] != "off" && !strings.HasPrefix(args[0], "wss://") && !strings.HasPrefix(args[0], "ws://127.0.0.1") {
			return errors.New("the address begins with wss://")
		}
		c.Relay = strings.TrimSuffix(args[0], "/")
		if args[0] == "off" {
			c.Relay = ""
		}
		if err := c.save(stateDir()); err != nil {
			return err
		}
	}
	fmt.Printf("relay:       %s\nthis Mac:    %s\n", c.Relay, id.macID())
	return nil
}

func serve() error {
	if err := os.MkdirAll(stateDir(), 0o700); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+port())
	if err != nil {
		return err
	}
	e := newEngine()
	sv := newServer(stateDir(), e)
	os.RemoveAll(sv.dir) // files left by a crash
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go sv.tidy(ctx)
	conf, err := loadConfig(stateDir())
	if err != nil {
		return err
	}
	if conf.Relay != "" {
		id, err := loadIdentity(stateDir())
		if err != nil {
			return err
		}
		go (&tunnel{sv: sv, id: id, url: conf.Relay}).run(ctx)
	}
	h := &http.Server{Handler: sv.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sv.close()
		h.Close()
	}()
	log.Printf("steno on %s, GigaAM from %s", ln.Addr(), installedGiga())
	err = h.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func agentPath() string {
	return filepath.Join(homeDir, "Library", "LaunchAgents", agentLabel+".plist")
}

func install() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	logs := filepath.Join(homeDir, "Library", "Logs", "steno.log")
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array><string>%s</string><string>serve</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ProcessType</key><string>Interactive</string>
  <key>EnvironmentVariables</key><dict><key>PATH</key><string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string></dict>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, agentLabel, esc(self), esc(logs), esc(logs))
	if err := os.WriteFile(agentPath(), []byte(plist), 0o644); err != nil {
		return err
	}
	uid := "gui/" + strconv.Itoa(os.Getuid())
	exec.Command("launchctl", "bootout", uid+"/"+agentLabel).Run()
	time.Sleep(time.Second) // it says it's gone before it is
	if out, err := exec.Command("launchctl", "bootstrap", uid, agentPath()).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl: %v %s", err, out)
	}
	fmt.Println("steno runs in the background now, and from login on. Log: " + logs)
	return nil
}
