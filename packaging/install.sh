#!/bin/sh
# Installs steno, speech recognition on this Mac: https://github.com/semenov/steno
#
#   curl -fsSL @BASE@/install.sh | sh
#   curl -fsSL @BASE@/install.sh | sh -s -- check
#   curl -fsSL @BASE@/install.sh | sh -s -- --json --app NAME --key-file FILE
#
# It downloads steno (a few MB) into a temporary folder and runs `steno setup` with the options
# given, or `steno check`, which installs nothing (`status` and `remove --yes` work so too). No password is asked for.

VERSION='@VERSION@'
URL='@URL@'
SHA256='@SHA256@'

main() {
	json=
	for a in "$@"; do [ "$a" = --json ] && json=1; done
	command=setup
	case "${1:-}" in
	check | setup | status | remove) command=$1; shift ;;
	esac

	[ "$(uname -s)" = Darwin ] || fail macos "steno is for a Mac"
	[ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ] ||
		fail intel "steno needs a Mac with Apple's chip (M1 or later); this one has Intel's"
	macos=$(sysctl -n kern.osproductversion)
	[ "${macos%%.*}" -ge 14 ] || fail macos "steno needs macOS 14 or later; this Mac has $macos"

	dir=$(mktemp -d) || fail failed "No temporary folder"
	trap 'rm -rf "$dir"' EXIT
	trap 'exit 1' HUP INT TERM
	curl -fsSL --retry 5 --retry-connrefused --connect-timeout 20 --speed-limit 1 --speed-time 30 -o "$dir/steno.zip" "$URL" ||
		fail offline "Couldn't download steno"
	[ "$(shasum -a 256 "$dir/steno.zip" | cut -d ' ' -f 1)" = "$SHA256" ] ||
		fail checksum "steno $VERSION isn't the file it should be"
	unzip -q "$dir/steno.zip" -d "$dir" || fail failed "Couldn't unpack steno"
	"$dir/steno" "$command" "$@" </dev/null
}

# As steno itself says it: a line of JSON, or words. `check` has an answer of its own form.
fail() {
	if [ -z "$json" ]; then
		echo "steno: $2" >&2
	elif [ "$command" = check ]; then
		printf '{"ok":false,"problems":[{"code":"%s","error":"%s"}]}\n' "$1" "$2"
	else
		printf '{"event":"error","code":"%s","error":"%s"}\n' "$1" "$2"
	fi
	exit 1
}

main "$@"
