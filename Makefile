# `make install` puts the command in ~/.local/bin; `steno install` runs it in the background.
# Renamed over the old one, so a running `steno serve` keeps its copy until it restarts.
BIN ?= $(HOME)/.local/bin/steno

install:
	go build -ldflags "-X main.version=dev-$$(git rev-parse --short HEAD)" -o $(BIN).new . && mv -f $(BIN).new $(BIN)

test:
	go vet ./... && go test -race ./...
	cd relay && go vet ./...
	tools/swift-test.sh

.PHONY: install test
