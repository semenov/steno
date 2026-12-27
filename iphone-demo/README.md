# Steno Lab — локальный потоковый GigaAM v4 на iPhone

Отдельное пробное приложение (`ai.semenov.stenolab`, только iPhone) для проверки потокового распознавания речи Sber GigaAM v4 (`v4_rnnt`, контекст 640 мс, голова `e2e`) прямо на iPhone через Core ML и Accelerate, без участия Мака и без внешних сторонних библиотек.

## Что уже проверено (конвертация и сверка с Маком на 60 реальных записях)

Потоковый энкодер `Zapformer` (фиксированный шаг 64 мел-кадра = 640 мс + 9 упакованных тензоров состояния) переведён в Core ML (`iOS 18+`), а извлечение 64-мел спектра, жадный декодер RNNT (`LSTM 320` + `Joint 1025`), порог тишины `−50 дБ` (`gate.go`) и фонетическая замена английских IT-терминов (`terms.go` + `sounds.go`) реализованы на Swift + `Accelerate` (`vDSP_mmul`).

- **Размер на диске (`.mlmodelc` + `aux.bin` 6,8 МБ):**
  - **FP16:** `476,4 МБ` + `6,8 МБ` = **483 МБ**
  - **INT8 (симметричное квантование весов):** `239,4 МБ` + `6,8 МБ` = **246 МБ** (в 5 раз меньше установки `steno` на Маке — 1,2 ГБ)
- **Сверка текста с PyTorch `giga.py` на Маке (60 реальных диктовок пользователя, 2191 слово, включая 15 записей с английскими IT-терминами и длинные записи до 2 мин 48 с):**
  - **Core ML FP16:** дословное совпадение (включая заглавные буквы и знаки препинания) в **58 из 60 записей**; расхождение **4 слова из 2191 (0,18%)**; на выборке из 15 записей с английскими IT-словами (609 слов) — **0,00% расхождений (15/15 дословно)**. На Маке работает в **65–67× быстрее речи** (в 2,8–3,5 раза быстрее PyTorch MPS).
  - **Core ML INT8 (246 МБ):** дословное совпадение в **39 из 60 записей**; расхождение **35 слов из 2191 (1,60%)**.

## Сборка и установка на iPhone

```sh
# 1. Сконвертировать веса из локальной копии steno (в репозиторий веса не кладутся):
python3 convert_gigaam_coreml.py --out-dir Resources

# 2. Сгенерировать проект и поставить на iPhone:
PHONE=00008140-0011744E3EDB001C
xcodegen generate
xcodebuild -project StenoLab.xcodeproj -scheme StenoLab -configuration Release \
  -destination "id=$PHONE" -derivedDataPath build -allowProvisioningUpdates build
xcrun devicectl device install app --device "$PHONE" build/Build/Products/Release-iphoneos/StenoLab.app

# 3. Положить скомпилированные модели в Documents/Models приложения:
xcrun devicectl device copy to --device "$PHONE" \
  --domain-type appDataContainer --domain-identifier ai.semenov.stenolab \
  --source Resources/GigaAMv4Step_int8.mlmodelc --destination Documents/Models/GigaAMv4Step_int8.mlmodelc
xcrun devicectl device copy to --device "$PHONE" \
  --domain-type appDataContainer --domain-identifier ai.semenov.stenolab \
  --source Resources/GigaAMv4Step_fp16.mlmodelc --destination Documents/Models/GigaAMv4Step_fp16.mlmodelc

# 4. Запустить приложение (или с флагом -autobench для автоматического прогона замеров):
xcrun devicectl device process launch --device "$PHONE" --terminate-existing ai.semenov.stenolab
```
