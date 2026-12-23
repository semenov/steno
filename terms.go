package main

import (
	"regexp"
	"strings"
	"unicode"
)

// GigaAM writes English words in Russian letters: "Лайф Транскрайб от Опен Аай". Known ones are
// put right by a list (baseTerms, from Hegemon); an app adds its own terms, which are looked for
// by their sound (sounds.go), or by how it says they're heard.

// Words as they were seen or surely would be. Whole words only, in any case; an ending after one
// goes ("в риал-тайме"). Only what can't be a Russian word.
var baseTerms = func() (out []replacement) {
	const end = `(?:а|у|е|ом|ы|и|ов)?`
	for _, t := range [][2]string{
		{`(?:оп[еэ]н|оп)[ -]?(?:а+[ийя]+|эй[ -]?ай)`, "OpenAI"},
		{`(?:лайф|лайв)[ -]тран[сз]крайб`, "Live Transcribe"},
		{`тран[сз]крайб`, "Transcribe"},
		{`р[иеэ]+[ая]?л[ -]?тайм` + end, "real-time"},
		{`(?:транслейт|танслейт)` + end, "Translate"},
		{`(?:ворк|уорк)[ -]?фло[уу]?`, "workflow"},
		{`клод[ -]код` + end, "Claude Code"},
		{`клод` + end, "Claude"},
		{`виспер` + end, "Whisper"},
		{`(?:гит|гид)[ -]?хаб` + end, "GitHub"},
		{`(?:икс|экс)[ -]?код` + end, "Xcode"},
		{`свифт[ -]?(?:ю[ -]?ай|юи)`, "SwiftUI"},
		{`мейк инстал+`, "make install"},
		{`мд`, "MD"},
	} {
		out = append(out, heardAs(t[0], t[1]))
	}
	return
}()

type replacement struct {
	re *regexp.Regexp
	to string
}

func heardAs(pattern, to string) replacement {
	return replacement{regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])` + pattern + `($|[^\p{L}\p{N}])`), strings.ReplaceAll(to, "$", "$$")}
}

func (r replacement) fix(s string) string {
	for range 2 { // two in a row share the space between them
		s = r.re.ReplaceAllString(s, "${1}"+r.to+"${2}")
	}
	return s
}

// A term is how a word is written and, if the app knows, how it's heard. In JSON a plain string
// is enough.
type term struct {
	Write string   `json:"write"`
	Heard []string `json:"heard,omitempty"`
}

type termSet struct {
	heard  []replacement
	sounds []soundTerm
}

const termsMost = 200

func newTerms(list []term) *termSet {
	t := &termSet{}
	for _, w := range list[:min(len(list), termsMost)] {
		to := strings.Join(strings.Fields(w.Write), " ")
		if to == "" || len(to) > 80 {
			continue
		}
		for _, h := range w.Heard {
			if h = strings.Join(strings.Fields(h), " "); h != "" && len(h) <= 200 {
				t.heard = append(t.heard, heardAs(strings.ReplaceAll(regexp.QuoteMeta(h), " ", "[ -]"), to))
			}
		}
		if s, ok := newSoundTerm(to); ok {
			t.sounds = append(t.sounds, s)
		}
	}
	return t
}

// fix: the app's own words come first, they know better than the common list.
func (t *termSet) fix(s string) string {
	if t != nil {
		for _, r := range t.heard {
			s = r.fix(s)
		}
		s = fixSounds(s, t.sounds)
	}
	for _, r := range baseTerms {
		s = r.fix(s)
	}
	return s
}

// A fixer keeps the text of a recording as it grows, and goes over its last sentences only: an
// hour's text would take longer each time.
type fixer struct {
	terms *termSet
	ready string // fixed for good
	tail  string // as the model wrote it
}

func (f *fixer) add(text string) {
	f.tail += text
	if len(f.tail) < 1000 {
		return
	}
	cut := 0
	for i, r := range f.tail[:len(f.tail)-300] {
		if unicode.IsSpace(r) && i > 0 && strings.ContainsRune(".!?", rune(f.tail[i-1])) {
			cut = i
		}
	}
	f.ready += f.terms.fix(f.tail[:cut])
	f.tail = f.tail[cut:]
}

func (f *fixer) text() string { return strings.TrimSpace(f.ready + f.terms.fix(f.tail)) }
