package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// config.json in the state folder.
type config struct {
	Relay string `json:"relay,omitempty"` // wss://...; without it steno is for this Mac only
	// How long the model stays in memory after the last recording; without it, 3 hours (gigaIdle).
	IdleMinutes int `json:"idle_minutes,omitempty"`
}

func loadConfig(state string) (c config, err error) {
	b, err := os.ReadFile(filepath.Join(state, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	return c, err
}

func (c config) save(state string) error {
	if err := os.MkdirAll(state, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(filepath.Join(state, "config.json"), append(b, '\n'), 0o600)
}
