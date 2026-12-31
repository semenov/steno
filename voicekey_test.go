package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVoiceKeyOpenRouter(t *testing.T) {
	t.Setenv(openRouterEnvKey, "")
	f := start(t)
	key, err := f.sv.apps.add("voicekey")
	if err != nil {
		t.Fatal(err)
	}
	dir := f.sv.voice.dir
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "enabled"), nil, 0600); err != nil {
		t.Fatal(err)
	}

	const apiKey = "sk-or-test-secret-steno-key"
	if err = os.WriteFile(f.sv.voice.keyFile, []byte(apiKey+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.sv.voice.fallbackKeyFile = filepath.Join(t.TempDir(), "missing_fallback_token")
	f.sv.voice.retryDelay = 5 * time.Millisecond

	var calls atomic.Int32
	var seenReq map[string]any
	var seenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		seenAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &seenReq)
		// First call simulates transient 503 to verify retry behavior.
		if n == 1 {
			http.Error(w, "upstream overloaded", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"id":       "gen-test-123",
			"model":    voiceModel,
			"provider": "DeepInfra",
			"choices": []map[string]any{
				{
					"message":       map[string]string{"content": "Слово 16000, Claude."},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     210,
				"completion_tokens": 14,
				"total_tokens":      224,
				"cost":              0.0000425,
			},
		})
	}))
	defer srv.Close()
	f.sv.voice.endpoint = srv.URL

	var logBuf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(oldOut) })

	send := func() string {
		c, _ := f.open(map[string]bool{"gate": false})
		c.audio(make([]byte, half))
		c.send(map[string]bool{"end": true})
		return *c.until(isFinal).Text
	}

	// Non-voicekey app still gets raw GigaAM transcript with trailing period and no LLM call.
	raw := send()
	if !strings.HasSuffix(raw, ".") {
		t.Fatal(raw)
	}
	if calls.Load() != 0 {
		t.Fatalf("non-voicekey app called OpenRouter %d times", calls.Load())
	}

	// VoiceKey gets proofread text with single trailing period removed, retries 503, and archives pair.
	f.key = key
	if got := send(); got != "Слово 16000, Claude" {
		t.Fatalf("got %q, want %q", got, "Слово 16000, Claude")
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 attempts (503 + 200), got %d", calls.Load())
	}
	if seenAuth != "Bearer "+apiKey {
		t.Fatalf("unexpected auth header: %q", seenAuth)
	}
	if seenReq["model"] != voiceModel {
		t.Fatalf("model: %v", seenReq["model"])
	}
	if seenReq["temperature"] != float64(0) {
		t.Fatalf("temperature: %v", seenReq["temperature"])
	}
	if reasoning, ok := seenReq["reasoning"].(map[string]any); !ok || reasoning["enabled"] != false {
		t.Fatalf("reasoning: %#v", seenReq["reasoning"])
	}
	if usageReq, ok := seenReq["usage"].(map[string]any); !ok || usageReq["include"] != true {
		t.Fatalf("usage: %#v", seenReq["usage"])
	}
	prov, ok := seenReq["provider"].(map[string]any)
	if !ok {
		t.Fatalf("missing provider routing: %#v", seenReq["provider"])
	}
	if prov["allow_fallbacks"] != false {
		t.Fatalf("allow_fallbacks: %#v", prov["allow_fallbacks"])
	}
	if prov["data_collection"] != voiceDataCollection {
		t.Fatalf("data_collection: %#v", prov["data_collection"])
	}
	for _, field := range []string{"order", "only"} {
		got, ok := prov[field].([]any)
		if !ok || len(got) != len(voiceProviders) {
			t.Fatalf("%s: %#v", field, prov[field])
		}
		for i, want := range voiceProviders {
			if got[i] != want {
				t.Fatalf("%s[%d] = %#v, want %q", field, i, got[i], want)
			}
		}
	}
	if quants, ok := prov["quantizations"].([]any); !ok || len(quants) != 1 || quants[0] != "fp8" {
		t.Fatalf("quantizations: %#v", prov["quantizations"])
	}
	if mp, ok := prov["max_price"].(map[string]any); !ok ||
		mp["prompt"] != voiceMaxPromptPrice || mp["completion"] != voiceMaxCompletionPrice {
		t.Fatalf("max_price: %#v", prov["max_price"])
	}

	// Second request succeeds on first attempt.
	if got := send(); got != "Слово 16000, Claude" {
		t.Fatalf("got %q", got)
	}

	archive := filepath.Join(dir, "archive-v1")
	files, _ := filepath.Glob(filepath.Join(archive, "*.json"))
	if len(files) != 2 {
		t.Fatal(files)
	}
	b, err := os.ReadFile(files[0])
	var d dictation
	if err != nil || json.Unmarshal(b, &d) != nil || d.Text != "Слово 16000, Claude" || d.Status != "ok" ||
		d.Request == nil || d.Request.Text != raw || d.Request.Model != voiceModel || d.Request.Reasoning != false ||
		d.Request.AllowFallbacks != false || d.Request.DataCollection != voiceDataCollection ||
		d.Request.MaxPrice == nil || d.Request.MaxPrice.Prompt != voiceMaxPromptPrice ||
		d.Request.MaxPrice.Completion != voiceMaxCompletionPrice ||
		d.Raw != raw || d.Answer != "Слово 16000, Claude." ||
		d.Usage == nil || d.Usage.Provider != "DeepInfra" || d.Usage.PromptTokens != 210 ||
		d.Usage.CompletionTokens != 14 || d.Usage.TotalTokens != 224 ||
		d.Usage.CostUSD != 0.0000425 || d.Usage.CostCents != 0.00425 ||
		strings.Contains(string(b), key) || strings.Contains(string(b), apiKey) ||
		strings.Contains(string(b), "Authorization") {
		t.Fatalf("wrong metadata: %s", b)
	}
	wav := strings.TrimSuffix(files[0], ".json") + ".wav"
	if info, err := os.Stat(wav); err != nil || info.Size() != half+44 || info.Mode().Perm() != 0600 {
		t.Fatal("wrong WAV")
	}

	logs := logBuf.String()
	if !strings.Contains(logs, "voicekey llm: status=ok model="+voiceModel+" provider=DeepInfra prompt_tokens=210 completion_tokens=14 total_tokens=224 cost_usd=0.00004250 cost_cents=0.004250") {
		t.Fatalf("missing structured cost log in:\n%s", logs)
	}
	if strings.Contains(logs, apiKey) || strings.Contains(logs, "Authorization") {
		t.Fatalf("secret leaked to logs:\n%s", logs)
	}

	// Missing OpenRouter key: safe fallback to GigaAM without single trailing period.
	if err = os.Remove(f.sv.voice.keyFile); err != nil {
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

func TestVoiceKeyTokenResolution(t *testing.T) {
	tmp := t.TempDir()
	stenoKey := filepath.Join(tmp, "openrouter_token")
	fallbackKey := filepath.Join(tmp, ".openrouter_token")
	v := voiceKey{keyFile: stenoKey, fallbackKeyFile: fallbackKey}

	t.Setenv(openRouterEnvKey, "")
	if k, src := v.openRouterKey(); k != "" || src != "" {
		t.Fatalf("expected empty key, got %q (%q)", k, src)
	}

	if err := os.WriteFile(fallbackKey, []byte("fallback-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if k, src := v.openRouterKey(); k != "fallback-token" || src != "default" {
		t.Fatalf("got %q (%q), want fallback-token (default)", k, src)
	}

	if err := os.WriteFile(stenoKey, []byte("  steno-token  \n"), 0600); err != nil {
		t.Fatal(err)
	}
	if k, src := v.openRouterKey(); k != "steno-token" || src != "steno" {
		t.Fatalf("got %q (%q), want steno-token (steno)", k, src)
	}

	t.Setenv(openRouterEnvKey, "env-token")
	if k, src := v.openRouterKey(); k != "env-token" || src != "env" {
		t.Fatalf("got %q (%q), want env-token (env)", k, src)
	}
}

func TestVoiceKeyRetryAndFallback(t *testing.T) {
	t.Setenv(openRouterEnvKey, "test-token")
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	defer srv.Close()

	v := voiceKey{endpoint: srv.URL, model: voiceModel, retryDelay: time.Millisecond}
	d := dictation{Raw: "Привет мир.", Text: "Привет мир."}
	v.edit(&d, make(chan struct{}))
	if d.Status != "fallback" || d.Text != "Привет мир." {
		t.Fatalf("unexpected 400 fallback: %+v", d)
	}
	if attempts.Load() != 1 {
		t.Fatalf("400 should not retry, got %d attempts", attempts.Load())
	}

	attempts.Store(0)
	srv500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "server error", http.StatusBadGateway)
	}))
	defer srv500.Close()

	v.endpoint = srv500.URL
	d = dictation{Raw: "Привет мир.", Text: "Привет мир."}
	v.edit(&d, make(chan struct{}))
	if d.Status != "fallback" || d.Text != "Привет мир." {
		t.Fatalf("unexpected 502 fallback: %+v", d)
	}
	if attempts.Load() != voiceMaxAttempts {
		t.Fatalf("expected %d attempts on 502, got %d", voiceMaxAttempts, attempts.Load())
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

	assertChecked := func(raw, ans, want string) {
		t.Helper()
		if got := checkedProofread(raw, ans); got != want {
			t.Fatalf("checkedProofread(%q, %q)\n got: %q\nwant: %q", raw, ans, got, want)
		}
	}

	// Delayed multi-word self-correction several sentences back.
	s := "Отнеси пакет в почтовый яшик. Ключ лежит слева. Я буду дома. Почтовый ящик."
	want := "Отнеси пакет в почтовый ящик. Ключ лежит слева. Я буду дома."
	assertChecked(s, s, want)
	assertChecked(s, want, want)

	// Delayed split-word correction (no overlapping match bug).
	s = "Установи скан ер. Я приду завтра. Установи сканер."
	want = "Установи сканер. Я приду завтра."
	assertChecked(s, want, want)
	assertChecked(s, "Установи сканер. Я приду завтра. Установи сканер.", want)

	// Delayed 1-word correction several sentences back.
	s = "Отнеси пакет в яшик. Ключ лежит слева. Я буду дома. Ящик."
	want = "Отнеси пакет в ящик. Ключ лежит слева. Я буду дома."
	assertChecked(s, want, want)

	// Delayed 3-sentence-back phrase swap.
	s = "Мы договорились встретиться у красного фонтана. Возьми с собой документы. Я приеду к шести. Потом зайдем в кафе. У круглого фонтана."
	want = "Мы договорились встретиться у круглого фонтана. Возьми с собой документы. Я приеду к шести. Потом зайдем в кафе."
	assertChecked(s, s, want)
	assertChecked(s, want, want)

	// Cross-alphabet tech terms + delayed correction.
	s = "Я вчера установил гит хаб и докер на мак. Потом проверил логи."
	ans := "Я вчера установил GitHub и Docker на Mac. Потом проверил логи."
	assertChecked(s, ans, ans)

	s = "Я вчера настроил дип сик локально. Потом проверил память. Все работает быстро. DeepSeek."
	ans = "Я вчера настроил DeepSeek локально. Потом проверил память. Все работает быстро. DeepSeek."
	assertChecked(s, ans, "Я вчера настроил DeepSeek локально. Потом проверил память. Все работает быстро.")

	// Acronym expansion and wrapper stripping.
	assertChecked("Мы подключили эй пи ай к серверу.", "<think>ok</think><текст>\nМы подключили API к серверу.\n</текст>", "Мы подключили API к серверу.")

	// Immediate comma self-correction (differs in spelling, sounds alike).
	s = "Отнеси пакет в почтовый яшик, почтовый ящик."
	assertChecked(s, "Отнеси пакет в почтовый ящик.", "Отнеси пакет в почтовый ящик.")

	// Ambiguous / intentional repeats and independent thoughts MUST be preserved.
	s = "Синий кот. Красный кот. Синий код."
	assertChecked(s, s, s)
	s = "Поедем на станцию лесная поляна. Встреча в полдень. Возьми билет. Лесная поляна."
	assertChecked(s, s, s)

	for _, tc := range []string{
		"Очень, очень важно!",
		"Я куплю хлеб. Я куплю соль.",
		"Сегодня не еду.",
		"Утром будет 15 градусов.",
		"Первая мысль. Вторая мысль. Первая мысль.",
	} {
		assertChecked(tc, "Сегодня еду.", tc)
		assertChecked(tc, tc, tc)
	}

	// Emphatic repeat deleted by model must be rejected.
	assertChecked("Это очень, очень важно!", "Это очень важно!", "Это очень, очень важно!")

	// Model answering a question instead of proofreading must be rejected.
	assertChecked("Сколько времени займет дорога?", "Около часа.", "Сколько времени займет дорога?")

	// Dropped negation must be rejected even if the rest is identical.
	assertChecked("Я сегодня не поеду в офис.", "Я сегодня поеду в офис.", "Я сегодня не поеду в офис.")
}

func TestVoiceKeyFillerAndSmoothing(t *testing.T) {
	assertChecked := func(raw, ans, want string) {
		t.Helper()
		if got := checkedProofread(raw, ans); got != want {
			t.Fatalf("checkedProofread(%q, %q)\n got: %q\nwant: %q", raw, ans, got, want)
		}
	}

	// Prompt explicitly covers filler removal and keeping emotional coloring / profanity uncensored.
	for _, wantSub := range []string{"слова-паразиты", "как бы", "это самое", "эмоциональную окраску", "нецензурную лексику"} {
		if !strings.Contains(instruction, wantSub) {
			t.Fatalf("instruction missing %q", wantSub)
		}
	}

	// Filler removal (single-word, multi-word, hesitation sounds).
	assertChecked(
		"Ну, как бы, это самое, я хотел сказать, типа, что надо починить сервер, короче, вот.",
		"Я хотел сказать, что надо починить сервер.",
		"Я хотел сказать, что надо починить сервер.",
	)
	assertChecked(
		"Я, э-э, как бы это сказать, завтра хочу с тобой, ну вот, встретиться по поводу, значит, этого проекта, ну и обсудить там детали.",
		"Я завтра хочу с тобой встретиться по поводу этого проекта и обсудить детали.",
		"Я завтра хочу с тобой встретиться по поводу этого проекта и обсудить детали.",
	)

	// Fillers adjacent to cross-alphabet tech term fixes.
	assertChecked("Это как бы гит хаб.", "Это GitHub.", "Это GitHub.")
	assertChecked(
		"В общем, блин, я вчера, типа, настроил гит хаб и докер на маке, и, так сказать, всё заработало.",
		"Блин, я вчера настроил GitHub и Docker на Mac, и всё заработало.",
		"Блин, я вчера настроил GitHub и Docker на Mac, и всё заработало.",
	)

	// Fillers with delayed self-correction (including leading filler on the correction).
	assertChecked(
		"Ну, как бы, отнеси пакет в почтовый яшик. Ключ лежит слева. Почтовый ящик.",
		"Отнеси пакет в почтовый ящик. Ключ лежит слева.",
		"Отнеси пакет в почтовый ящик. Ключ лежит слева.",
	)
	assertChecked(
		"Отнеси пакет в почтовый яшик. Ключ лежит слева. Ну, в смысле, почтовый ящик.",
		"Отнеси пакет в почтовый ящик. Ключ лежит слева.",
		"Отнеси пакет в почтовый ящик. Ключ лежит слева.",
	)

	// Light smoothing: connectors, missing glue word, agreement, local word order, modal smoothing.
	assertChecked(
		"Он, значит, сказал, типа, придёт завтра, для того чтобы мы, в общем-то, всё обсудили.",
		"Он сказал, что придёт завтра, чтобы мы всё обсудили.",
		"Он сказал, что придёт завтра, чтобы мы всё обсудили.",
	)
	assertChecked(
		"Он сказал то, что придёт завтра.",
		"Он сказал, что придёт завтра.",
		"Он сказал, что придёт завтра.",
	)
	assertChecked(
		"Мы опоздали из-за того, что пошёл дождь.",
		"Мы опоздали потому что пошёл дождь.",
		"Мы опоздали потому что пошёл дождь.",
	)
	assertChecked(
		"У меня, эм, есть два задача, которые, как бы, нужно решить.",
		"У меня есть две задачи, которые нужно решить.",
		"У меня есть две задачи, которые нужно решить.",
	)
	assertChecked(
		"Я завтра, как бы, хочу с тобой встретиться.",
		"Я хочу встретиться с тобой завтра.",
		"Я хочу встретиться с тобой завтра.",
	)
	assertChecked(
		"Возможно, завтра будет дождь.",
		"Может быть, завтра будет дождь.",
		"Может быть, завтра будет дождь.",
	)
	assertChecked(
		"Он, наверное, успеет к ужину.",
		"Он, скорее всего, успеет к ужину.",
		"Он, скорее всего, успеет к ужину.",
	)

	// Emotional coloring and profanity preserved while fillers are removed.
	assertChecked(
		"Блядь, ну это самое, короче, опять этот ебаный сервер упал, пиздец какой-то!",
		"Блядь, опять этот ебаный сервер упал, пиздец какой-то!",
		"Блядь, опять этот ебаный сервер упал, пиздец какой-то!",
	)
	assertChecked(
		"Охренеть, ну типа, я реально задолбался, блин, чинить эту хуйню каждый день, вот честно говоря.",
		"Охренеть, я реально задолбался, блин, чинить эту хуйню каждый день.",
		"Охренеть, я реально задолбался, блин, чинить эту хуйню каждый день.",
	)

	// Censoring, softening, or silently deleting profanity MUST be rejected.
	rawProf := "Блядь, опять сервер упал!"
	assertChecked(rawProf, "Опять сервер упал!", rawProf)
	assertChecked(rawProf, "Блин, опять сервер упал!", rawProf)
	assertChecked(rawProf, "Б*ядь, опять сервер упал!", rawProf)
	assertChecked(rawProf, "***, опять сервер упал!", rawProf)

	// Emphatic repetition preserved while fillers removed; deleting the repeat MUST be rejected.
	assertChecked(
		"Короче, это, типа, очень, очень важно!",
		"Это очень, очень важно!",
		"Это очень, очень важно!",
	)
	assertChecked(
		"Короче, это, типа, очень, очень важно!",
		"Это очень важно!",
		"Короче, это, типа, очень, очень важно!",
	)

	// Hallucinations, dropped thoughts, changed numbers/negations, moved negations, dropped mood/uncertainty MUST be rejected.
	assertChecked(
		"Ну, это самое, сколько времени займёт дорога?",
		"Около часа.",
		"Ну, это самое, сколько времени займёт дорога?",
	)
	assertChecked(
		"Сегодня нужно купить молоко.",
		"Сегодня нужно купить молоко и хлеб.",
		"Сегодня нужно купить молоко.",
	)
	assertChecked(
		"Надо починить авторизацию и обновить базу данных.",
		"Надо починить авторизацию.",
		"Надо починить авторизацию и обновить базу данных.",
	)
	assertChecked(
		"Я куплю хлеб. Я куплю соль.",
		"Я куплю хлеб.",
		"Я куплю хлеб. Я куплю соль.",
	)
	assertChecked(
		"Ну, короче, сегодня я не поеду в офис, там 15 градусов.",
		"Сегодня я поеду в офис, там 15 градусов.",
		"Ну, короче, сегодня я не поеду в офис, там 15 градусов.",
	)
	assertChecked(
		"Ну, короче, сегодня я не поеду в офис, там 15 градусов.",
		"Сегодня я не поеду в офис, там 20 градусов.",
		"Ну, короче, сегодня я не поеду в офис, там 15 градусов.",
	)
	assertChecked(
		"Я сегодня не поеду, а завтра поеду.",
		"Я сегодня поеду, а завтра не поеду.",
		"Я сегодня не поеду, а завтра поеду.",
	)
	assertChecked(
		"Я бы пошёл домой.",
		"Я пошёл домой.",
		"Я бы пошёл домой.",
	)
	assertChecked(
		"Возможно, завтра будет дождь.",
		"Завтра будет дождь.",
		"Возможно, завтра будет дождь.",
	)
}
