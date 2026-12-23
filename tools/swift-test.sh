#!/bin/sh
# The Swift package's tests, against a real steno and a real relay on this Mac, with scratch state
# and a stand-in for the model. The tests start and stop them (swift/Tests).
set -e
cd "$(dirname "$0")/.."
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
go build -o "$T/steno" .
(cd relay && go build -o "$T/relay" .)
mkdir -p "$T/state/gigaam/venv/bin"
cp testdata/fake-giga.py "$T/state/gigaam/venv/bin/python"
chmod +x "$T/state/gigaam/venv/bin/python"
STENO_TEST_DIR="$T" swift test "$@"
