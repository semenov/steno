package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
)

// Where everything of steno's is. STENO_STATE (and STENO_PORT) make another steno, wholly apart
// from the real one: its state, program, service, plist and log. For tests and scratch servers.

var homeDir, _ = os.UserHomeDir()

func appSupport(name string) string {
	return filepath.Join(homeDir, "Library", "Application Support", name)
}

func scratch() bool { return os.Getenv("STENO_STATE") != "" }

func stateDir() string {
	if d := os.Getenv("STENO_STATE"); d != "" {
		if abs, err := filepath.Abs(d); err == nil {
			return abs
		}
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

// agentLabel is the service's name for launchd.
func agentLabel() string {
	if scratch() {
		h := sha256.Sum256([]byte(stateDir()))
		return "ai.semenov.steno.scratch-" + hex.EncodeToString(h[:4])
	}
	return "ai.semenov.steno"
}

func agentPath() string {
	return filepath.Join(homeDir, "Library", "LaunchAgents", agentLabel()+".plist")
}

func binPath() string {
	if scratch() {
		return filepath.Join(stateDir(), "bin", "steno")
	}
	return filepath.Join(homeDir, ".local", "bin", "steno")
}

func logPath() string {
	if scratch() {
		return filepath.Join(stateDir(), "steno.log")
	}
	return filepath.Join(homeDir, "Library", "Logs", "steno.log")
}

// ownGiga is this steno's folder with the model and its Python.
func ownGiga() string { return filepath.Join(stateDir(), "gigaam") }

func gigaPython(dir string) string { return filepath.Join(dir, "venv", "bin", "python") }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// installedGiga is the one to run with: this state's own, else the real steno's (for scratch
// servers), else Hegemon's, which is only ever read.
func installedGiga() string {
	for _, d := range []string{ownGiga(), filepath.Join(appSupport("steno"), "gigaam")} {
		if exists(gigaPython(d)) {
			return d
		}
	}
	return filepath.Join(appSupport("hegemon"), "gigaam")
}
