#!/bin/sh
# Builds a release into dist/: steno for Apple's chips, install.sh and latest.json. Publishes
# nothing, only says how. docs/install.md has what Apple's part needs.
#
#   tools/release.sh 0.1.0
#
# STENO_BASE: where the files will be (the default is main.go's `releases`). With a "Developer ID
# Application" certificate in the keychain it's signed with it, and with a notarytool profile
# named "steno" notarized; without them it's signed for nobody, which works for install.sh.
set -e
cd "$(dirname "$0")/.."
V="${1:?a version, like 0.1.0}"
BASE="${STENO_BASE:-https://github.com/semenov/steno/releases/latest/download}"
rm -rf dist
mkdir dist
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "-s -w -X main.version=$V -X main.releases=$BASE" -o dist/steno .

ID=$(security find-identity -v -p codesigning | sed -n 's/.*"\(Developer ID Application: .*\)"/\1/p' | head -1)
if [ -n "$ID" ]; then
  codesign --force --options runtime --timestamp --identifier ai.semenov.steno --sign "$ID" dist/steno
else
  codesign --force --identifier ai.semenov.steno --sign - dist/steno
  echo "NOT signed with a Developer ID: there's none in the keychain" >&2
fi
codesign --verify --strict dist/steno
ditto -c -k dist/steno dist/steno-macos-arm64.zip
if [ -n "$ID" ] && xcrun notarytool history --keychain-profile steno >/dev/null 2>&1; then
  xcrun notarytool submit dist/steno-macos-arm64.zip --keychain-profile steno --wait | tee dist/notary.txt
  grep -q "status: Accepted" dist/notary.txt
  rm dist/notary.txt
else
  echo "NOT notarized: no Developer ID or no notarytool profile \"steno\"" >&2
fi

SHA=$(shasum -a 256 dist/steno-macos-arm64.zip | cut -d ' ' -f 1)
# On GitHub, this version's own address: "latest" may become another one between two downloads.
URL="$(echo "$BASE" | sed "s|/releases/latest/download$|/releases/download/v$V|")/steno-macos-arm64.zip"
sed -e "s|@BASE@|$BASE|g" -e "s|@VERSION@|$V|" -e "s|@URL@|$URL|" -e "s|@SHA256@|$SHA|" packaging/install.sh > dist/install.sh
printf '{"version": "%s", "url": "%s", "size": %s, "sha256": "%s"}\n' "$V" "$URL" "$(stat -f %z dist/steno-macos-arm64.zip)" "$SHA" > dist/latest.json
rm dist/steno
ls -l dist
echo "To publish: gh release create v$V dist/* --title 'steno $V'"
