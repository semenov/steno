#!/bin/sh
# Сборка, установка на iPhone и копирование уже скомпилированных Core ML моделей GigaAM v4.
# Запуск: ./install-and-bench.sh [--autobench]
set -eu

cd "$(dirname "$0")"
PHONE="${PHONE:-00008140-0011744E3EDB001C}"
SCRATCH_MODELS="/Users/semenov/Library/Application Support/hegemon/antigravity/antigravity-cli/brain/be50d103-f58c-434d-abb0-b15d11de94cd/scratch/Models"

mkdir -p Resources
if [ -d "$SCRATCH_MODELS/GigaAMv4Step_int8.mlmodelc" ]; then
    cp "$SCRATCH_MODELS/gigaam_v4_aux.bin" Resources/
    cp "$SCRATCH_MODELS/gigaam_v4_vocab.json" Resources/
    MODELS_SRC="$SCRATCH_MODELS"
elif [ -d "Resources/GigaAMv4Step_int8.mlmodelc" ]; then
    MODELS_SRC="Resources"
else
    echo "Конвертирую GigaAM v4 в Core ML..."
    /Users/semenov/Library/Application\ Support/steno/gigaam/venv/bin/python convert_gigaam_coreml.py --out-dir Resources
    MODELS_SRC="Resources"
fi

echo "1/4. Генерация проекта и сборка StenoLab (Release)..."
xcodegen generate
xcodebuild -project StenoLab.xcodeproj -scheme StenoLab -configuration Release \
    -destination "id=$PHONE" -derivedDataPath build -allowProvisioningUpdates build

echo "2/4. Установка StenoLab.app на iPhone ($PHONE)..."
xcrun devicectl device install app --device "$PHONE" build/Build/Products/Release-iphoneos/StenoLab.app

echo "3/4. Копирование Core ML моделей (INT8 239 МБ и FP16 476 МБ) в Documents/Models..."
TMP_STAGE="$(mktemp -d)"
trap 'rm -rf "$TMP_STAGE"' EXIT
mkdir -p "$TMP_STAGE/Models"
cp -Rc "$MODELS_SRC/GigaAMv4Step_int8.mlmodelc" "$TMP_STAGE/Models/"
cp -Rc "$MODELS_SRC/GigaAMv4Step_fp16.mlmodelc" "$TMP_STAGE/Models/"
xcrun devicectl device copy to --device "$PHONE" \
    --domain-type appDataContainer --domain-identifier ai.semenov.stenolab \
    --source "$TMP_STAGE/Models" --destination Documents/Models

echo "4/4. Запуск Steno Lab на iPhone..."
if [ "${1:-}" = "--autobench" ]; then
    xcrun devicectl device process launch --device "$PHONE" --terminate-existing ai.semenov.stenolab -autobench
    echo "Автозамер запущен на iPhone. Результаты пишутся в Documents/bench_results.json контейнера ai.semenov.stenolab."
else
    xcrun devicectl device process launch --device "$PHONE" --terminate-existing ai.semenov.stenolab
    echo "Готово: Steno Lab запущен на iPhone."
fi
