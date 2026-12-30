package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestVoiceKey(t *testing.T) {
	f := start(t)
	key, err := f.sv.apps.add("voicekey")
	if err != nil {
		t.Fatal(err)
	}
	dir := f.sv.voice.dir
	if err = os.MkdirAll(filepath.Join(dir, "env/bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "enabled"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "env/bin/python"), []byte(`#!/bin/sh
echo '{"ready":true}'
while IFS= read -r line; do
  echo '{"answer":"Готово.","text":"Готово."}'
done
`), 0700); err != nil {
		t.Fatal(err)
	}
	send := func() string {
		c, _ := f.open(map[string]bool{"gate": false})
		c.audio(make([]byte, half))
		c.send(map[string]bool{"end": true})
		return *c.until(isFinal).Text
	}
	// Non-voicekey app still gets raw GigaAM transcript with trailing period.
	raw := send()
	if !strings.HasSuffix(raw, ".") {
		t.Fatal(raw)
	}
	// VoiceKey gets proofread text with single trailing period removed, and archives pair.
	f.key = key
	if got := send(); got != "Готово" {
		t.Fatal(got)
	}
	// Second request reuses warm worker seamlessly.
	if got := send(); got != "Готово" {
		t.Fatal(got)
	}
	archive := filepath.Join(dir, "archive-v1")
	files, _ := filepath.Glob(filepath.Join(archive, "*.json"))
	if len(files) != 2 {
		t.Fatal(files)
	}
	b, err := os.ReadFile(files[0])
	var d dictation
	if err != nil || json.Unmarshal(b, &d) != nil || d.Text != "Готово" || d.Status != "ok" ||
		d.Request == nil || d.Request.Text != raw || d.Raw != raw || d.Answer != "Готово." ||
		strings.Contains(string(b), key) {
		t.Fatalf("wrong metadata: %s", b)
	}
	wav := strings.TrimSuffix(files[0], ".json") + ".wav"
	if info, err := os.Stat(wav); err != nil || info.Size() != half+44 || info.Mode().Perm() != 0600 {
		t.Fatal("wrong WAV")
	}

	// Simulate worker disappearance: fallback returns GigaAM without single trailing period.
	f.sv.voice.dropProc(f.sv.voice.proc, true)
	if err = os.Remove(filepath.Join(dir, "env/bin/python")); err != nil {
		t.Fatal(err)
	}
	if got := send(); got != strings.TrimSuffix(raw, ".") {
		t.Fatalf("got %q, want %q", got, strings.TrimSuffix(raw, "."))
	}

	// Rotation deletes oldest matching pair(s) and never touches unrelated files.
	other := filepath.Join(archive, "old.wav")
	if err = os.WriteFile(other, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	allJSON, _ := filepath.Glob(filepath.Join(archive, "*.json"))
	if len(allJSON) != 3 {
		t.Fatal(allJSON)
	}
	// Leave room for 2 pairs only (oldest pair must be evicted).
	pairSize := int64(half + 44 + len(b) + 1)
	if err = makeRoom(archive, pairSize*2+200); err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir(archive)
	if exists(files[0]) || exists(wav) || !exists(other) {
		t.Fatalf("unexpected rotation state: %v", left)
	}
	if len(left) != 5 { // 2 remaining pairs (4 files) + old.wav
		t.Fatalf("expected 5 files left, got %d", len(left))
	}
}

func TestSelfCorrection(t *testing.T) {
	for _, s := range []string{"Да!", "Да?", "Да…", "Да..."} {
		if keyboardText(s) != s {
			t.Fatal(s)
		}
	}
	if got := keyboardText("Привет."); got != "Привет" {
		t.Fatal(got)
	}
	if got := keyboardText("Первое. Второе."); got != "Первое. Второе" {
		t.Fatal(got)
	}
	cmd := exec.Command("python3", "-B", "-c", `
from proofread import checked

# Delayed multi-word self-correction several sentences back
s = "Отнеси пакет в почтовый яшик. Ключ лежит слева. Я буду дома. Почтовый ящик."
assert checked(s, s) == "Отнеси пакет в почтовый ящик. Ключ лежит слева. Я буду дома."
assert checked(s, "Отнеси пакет в почтовый ящик. Ключ лежит слева. Я буду дома.") == "Отнеси пакет в почтовый ящик. Ключ лежит слева. Я буду дома."

# Delayed split-word correction (no overlapping match bug)
s = "Установи скан ер. Я приду завтра. Установи сканер."
assert checked(s, "Установи сканер. Я приду завтра.") == "Установи сканер. Я приду завтра."
assert checked(s, "Установи сканер. Я приду завтра. Установи сканер.") == "Установи сканер. Я приду завтра."

# Delayed 1-word correction several sentences back
s = "Отнеси пакет в яшик. Ключ лежит слева. Я буду дома. Ящик."
assert checked(s, "Отнеси пакет в ящик. Ключ лежит слева. Я буду дома.") == "Отнеси пакет в ящик. Ключ лежит слева. Я буду дома."

# Delayed 3-sentence-back phrase swap
s = "Мы договорились встретиться у красного фонтана. Возьми с собой документы. Я приеду к шести. Потом зайдем в кафе. У круглого фонтана."
assert checked(s, s) == "Мы договорились встретиться у круглого фонтана. Возьми с собой документы. Я приеду к шести. Потом зайдем в кафе."

# Cross-alphabet tech terms + delayed correction
s = "Я вчера установил гит хаб и докер на мак. Потом проверил логи."
ans = "Я вчера установил GitHub и Docker на Mac. Потом проверил логи."
assert checked(s, ans) == ans

s = "Я вчера настроил дип сик локально. Потом проверил память. Все работает быстро. DeepSeek."
ans = "Я вчера настроил DeepSeek локально. Потом проверил память. Все работает быстро. DeepSeek."
assert checked(s, ans) == "Я вчера настроил DeepSeek локально. Потом проверил память. Все работает быстро."

# Immediate comma self-correction (differs in spelling, sounds alike)
s = "Отнеси пакет в почтовый яшик, почтовый ящик."
assert checked(s, "Отнеси пакет в почтовый ящик.") == "Отнеси пакет в почтовый ящик."

# Ambiguous / intentional repeats and independent thoughts MUST be preserved
s = "Синий кот. Красный кот. Синий код."
assert checked(s, s) == s
s = "Поедем на станцию лесная поляна. Встреча в полдень. Возьми билет. Лесная поляна."
assert checked(s, s) == s

for s in (
    "Очень, очень важно!",
    "Я куплю хлеб. Я куплю соль.",
    "Сегодня не еду.",
    "Утром будет 15 градусов.",
    "Первая мысль. Вторая мысль. Первая мысль.",
):
    assert checked(s, "Сегодня еду.") == s
    assert checked(s, s) == s

# Emphatic repeat deleted by model must be rejected
assert checked("Это очень, очень важно!", "Это очень важно!") == "Это очень, очень важно!"

# Model answering a question instead of proofreading must be rejected
assert checked("Сколько времени займет дорога?", "Около часа.") == "Сколько времени займет дорога?"
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
