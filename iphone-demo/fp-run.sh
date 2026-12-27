#!/bin/bash
# Run from iphone-demo, with PHONE set. Each launch starts a new Steno Lab process.
set -eu
: "${PHONE:?}"
cd "$(dirname "$0")"
app=ai.semenov.stenolab
run_probe() {
    local name=$1 wait=$2 ticks=$3
    shift 3
    local out=build/"$name".jsonl
    echo "Запуск $name"
    xcrun devicectl device process launch --device "$PHONE" --terminate-existing "$app" -- -fpProbe "$@"
    for ((i=1;i<=ticks;i++)); do
        sleep "$wait"
        echo "$i/$ticks Проверяю $name"
        if xcrun devicectl device copy from --timeout 20 --device "$PHONE" --domain-type appDataContainer --domain-identifier "$app" --source Documents/fp-probe.jsonl --destination "$out"; then
            if grep -q '"event":"error"' "$out"; then tail -1 "$out"; return 1; fi
            if grep -q '"event":"done"' "$out"; then echo "Завершён $name"; return 0; fi
            tail -1 "$out" | cut -c1-150
        fi
    done
    return 1
}
case "$1" in
    short)
        ./install-and-bench.sh --install-only
        run_probe gpu-first 8 16 -gpuFirst
        run_probe gpu-repeat 8 16 -gpuFirst
        xcrun devicectl device install app --device "$PHONE" build/DD/Build/Products/Release-iphoneos/StenoLab.app
        run_probe auto-first 8 16
        run_probe auto-repeat 8 16
        ;;
    long) run_probe ten-each 60 27 -tenMinutes -gpuFirst ;;
    reverse) run_probe ten-reverse 60 27 -tenMinutes ;;
    *) exit 2 ;;
esac
