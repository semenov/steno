package main

import (
	"strings"
	"testing"
)

func TestBaseTerms(t *testing.T) { // Hegemon's TestFixTerms
	for in, want := range map[string]string{
		"А как Риалтайм Танслейт работает?":     "А как real-time Translate работает?",
		"Лайф Транскрайб от Опен Аай есть":      "Live Transcribe от OpenAI есть",
		"ввода с оп ай. То тогда":               "ввода с OpenAI. То тогда",
		"я в риал-тайме сейчас проверю":         "я в real-time сейчас проверю",
		"вот прям воркфлоу.":                    "вот прям workflow.",
		"из клиента Клода зайти, клод, клоду":   "из клиента Claude зайти, Claude, Claude",
		"сохрани в МД-шке всё":                  "сохрани в MD-шке всё",
		"Клод код и гитхаб":                     "Claude Code и GitHub",
		"реальный опенинг, клоун, опера, кладу": "реальный опенинг, клоун, опера, кладу",
	} {
		if got := (*termSet)(nil).fix(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestAppTerms(t *testing.T) {
	words := newTerms([]term{{Write: "Tailscale"}, {Write: "Docker"}, {Write: "Kubernetes"}, {Write: "SwiftUI"},
		{Write: "Postgres"}, {Write: "homebase"}, {Write: "API"}, {Write: "VPN"}, {Write: "Hiddify"}, {Write: "Grafana"},
		{Write: "Eleven Labs"}, {Write: "Семёнов"}, {Write: "steno", Heard: []string{"стена", "стен о"}}, {Write: "GitHub Actions"},
		{Write: "Cloudflare"}, {Write: "Xcode"}, {Write: "$5"}, {Write: "commit"}, {Write: "deploy"}})
	for in, want := range map[string]string{
		"Подними тейлскейл и докер.":            "Подними Tailscale и Docker.",
		"в кубернетисе, в Кубернетесе":          "в Kubernetes, в Kubernetes",
		"на свифт ю ай, на Свифт-юай":           "на SwiftUI, на SwiftUI",
		"постгрес и хоумбейс":                   "Postgres и homebase",
		"через апи, эй пи ай и ВПН, ви пи эн":   "через API, API и VPN, VPN",
		"илевен лабс, левен лапс":               "Eleven Labs, Eleven Labs",
		"графана у семёнов":                     "Grafana у Семёнов",
		"запусти стена":                         "запусти steno",
		"гитхаб экшенс":                         "GitHub Actions",
		"клаудфлер, github, tail scale":         "Cloudflare, GitHub, Tailscale",
		"сделай коммит и деплой":                "сделай commit и deploy",
		"дикарь стоит в доке, а поп и комета":   "дикарь стоит в доке, а поп и комета",
		"дорога, комната, постоянно, икота, да": "дорога, комната, постоянно, икота, да",
	} {
		if got := words.fix(in); got != want && got != strings.ReplaceAll(want, "GitHub,", "github,") {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

// Going over the last sentences only gives the same as going over all of it.
func TestFixer(t *testing.T) {
	text := strings.Repeat(" Клод код пишет в гитхаб. Потом опен аай, и ещё раз в риал-тайме!", 60)
	f, r := fixer{}, []rune(text)
	for i := 0; i < len(r); i += 7 {
		f.add(string(r[i:min(i+7, len(r))]))
	}
	if want := strings.TrimSpace((*termSet)(nil).fix(text)); f.text() != want {
		t.Fatalf("got %q", f.text())
	}
	if len(f.tail) > 1100 {
		t.Fatal(len(f.tail))
	}
}

func BenchmarkTerms(b *testing.B) {
	var list []term
	for _, w := range strings.Fields(strings.Repeat("Tailscale Docker Kubernetes SwiftUI Postgres homebase API VPN Grafana Cloudflare ", 10)) {
		list = append(list, term{Write: w})
	}
	words := newTerms(list)
	text := strings.Repeat("обычная речь о том, что надо сделать сегодня. ", 24)
	for b.Loop() {
		words.fix(text)
	}
}
