#!/bin/sh
set -eu
cd "$(dirname "$0")"
: "${PHONE:?Set PHONE to your iPhone UDID}"
src="${MODELS_SRC:-build/Models}"
mkdir -p Resources/Models
for name in gigaam_v4_aux.bin gigaam_v4_vocab.json; do
    cp "$src/$name" Resources/
done
for variant in int8 fp16; do
    name=GigaAMv4Step_$variant.mlmodelc
    mkdir -p "Resources/Models/$name"
    cp -R "$src/$name/." "Resources/Models/$name/"
done
if [ ! -f build/BenchAudio/manifest.json ]; then python3 synthetic.py; fi
mkdir -p Resources/BenchAudio
cp build/BenchAudio/manifest.json build/BenchAudio/words[0-3].wav Resources/BenchAudio/
xcodegen generate
xcodebuild -quiet -project StenoLab.xcodeproj -scheme StenoLab -configuration Release \
    -destination "id=$PHONE" -derivedDataPath build/DD -allowProvisioningUpdates build
app=build/DD/Build/Products/Release-iphoneos/StenoLab.app
test -f "$app/BenchAudio/manifest.json"
test -d "$app/Models/GigaAMv4Step_int8.mlmodelc"
du -sh "$app"
xcrun devicectl device install app --device "$PHONE" "$app"
if [ "${1:-}" = "--install-only" ]; then exit 0; fi
if [ "${1:-}" = "--autobench" ]; then set -- -autobench; else set --; fi
xcrun devicectl device process launch --device "$PHONE" --terminate-existing ai.semenov.stenolab -- "$@"
