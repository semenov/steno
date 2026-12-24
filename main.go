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
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const usage = `steno: speech recognition on this Mac, for your own apps

  steno check                    will it do on this Mac, and what does it take
  steno setup                    install all of it, or go on with a stopped installation
        [--app <name> --key-file <file>]   and let an app in, its key in that file
  steno status                   is it installed, does it run, which version
  steno update [--check]         go over to the latest version
  steno remove --yes             delete all of it: service, model, keys, recordings
        these five take --json, for an app that runs them (docs/install.md)
  steno version

  steno serve                    run the service here, on 127.0.0.1:8190
  steno install | uninstall      only the background service, from login on
  steno app add <name>           let an app in; prints its key and its link, once
        [--key-file <file>]      or puts the key in a file, if a good one isn't there
  steno app list
  steno app revoke <name>        its key stops working at once
  steno app keep <name> on|off   keep its recordings on this Mac (off at first)
  steno relay [wss://... | off]  reach this Mac from outside through a relay (then restart steno)
`

func newEngine() *engine {
	d := installedGiga()
	return &engine{python: gigaPython(d), models: filepath.Join(d, "models"), dir: stateDir(), stall: gigaStall, idle: gigaIdle}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if err != errReported {
			fmt.Fprintln(os.Stderr, "steno:", err)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	apps := appList{filepath.Join(stateDir(), "apps.json")}
	if len(args) > 0 && args[0] == "relay" {
		return relayCommand(args[1:])
	}
	if len(args) > 0 {
		if known, ok := setupCommands[args[0]]; ok {
			return setupLike(args[0], args[1:], known)
		}
	}
	switch strings.Join(args[:min(2, len(args))], " ") {
	case "version", "--version":
		fmt.Println(version)
		return nil
	case "serve":
		return serve()
	case "install":
		return install()
	case "uninstall":
		if err := stopAgent(); err != nil {
			return err
		}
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
		if len(args) == 5 && args[3] == "--key-file" {
			return apps.ensure(args[2], args[4])
		}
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

// The commands an app runs, and their options: true, with a value.
var setupCommands = map[string]map[string]bool{
	"check":  {"json": false},
	"setup":  {"json": false, "app": true, "key-file": true},
	"status": {"json": false},
	"update": {"json": false, "check": false},
	"remove": {"json": false, "yes": false},
}

func setupLike(name string, args []string, known map[string]bool) error {
	r := newReporter(slices.Contains(args, "--json"))
	o, err := options(args, known)
	_, yes := o["yes"]
	_, check := o["check"]
	if err == nil {
		switch name {
		case "check":
			err = checkCommand(r)
		case "setup":
			err = setupCommand(r, o["app"], o["key-file"])
		case "status":
			err = statusCommand(r)
		case "update":
			err = updateCommand(r, check)
		case "remove":
			err = removeCommand(r, yes)
		}
	}
	if err == nil || err == errReported {
		return err
	}
	return r.failed(err)
}

// install is only the service, for a steno from the sources.
func install() error {
	if _, err := placeProgram(); err != nil {
		return err
	}
	if err := stopAgent(); err != nil {
		return err
	}
	if err := startAgent(); err != nil {
		return err
	}
	fmt.Println("steno runs in the background now, and from login on. Log: " + logPath())
	return nil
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
	if conf.IdleMinutes > 0 {
		e.idle = time.Duration(conf.IdleMinutes) * time.Minute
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
	log.Printf("steno %s on %s, GigaAM from %s", version, ln.Addr(), installedGiga())
	err = h.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
