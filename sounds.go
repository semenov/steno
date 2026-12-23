package main

import (
	"math"
	"slices"
	"strings"
	"unicode"
)

// Finding an English term in Russian letters by its sound: "тейлскейл" is Tailscale. Both are
// brought to the same rough sounds and compared; how a term is read is guessed twice, by English
// rules and letter by letter, as Russians often do. Ordinary Russian words must stay, so what's
// not clearly the term is left alone (docs/recognition.md); the app can always say how it's heard.

type soundTerm struct {
	write  string
	plain  string   // letters and digits only, lowercase
	sounds [][]rune // compared with some tolerance
	exact  [][]rune // compared as they are: short ones
	words  int
}

// How a word may differ, as a part of its length.
const (
	soundSlack = 0.13
	endingCost = 0.3 // for taking a Russian ending off
)

var letterNames = map[rune]string{'a': "эи", 'b': "би", 'c': "си", 'd': "ди", 'e': "и", 'f': "эф", 'g': "джи",
	'h': "эич", 'i': "аи", 'j': "джэи", 'k': "кэи", 'l': "эл", 'm': "эм", 'n': "эн", 'o': "оу", 'p': "пи",
	'q': "киу", 'r': "ар", 's': "эс", 't': "ти", 'u': "иу", 'v': "ви", 'w': "даблиу", 'x': "экс", 'y': "уаи", 'z': "зэт"}

func newSoundTerm(write string) (soundTerm, bool) {
	t := soundTerm{write: write, plain: plainLetters(write)}
	parts := termParts(write)
	t.words = len(parts)
	latin := false
	english, letters := "", ""
	for _, p := range parts {
		low := []rune(strings.ToLower(p))
		if !isLatin(low[0]) {
			english, letters = english+cyrSounds(string(low)), letters+cyrSounds(string(low))
			continue
		}
		latin = true
		if len(low) <= 5 && p == strings.ToUpper(p) { // API: "эй пи ай", "апи"
			spelled := ""
			for _, r := range low {
				spelled += letterNames[r]
			}
			if len(parts) == 1 {
				t.words = len(low)
				if len(low) >= 3 {
					t.exact = append(t.exact, []rune(latinSounds(p, false)))
				}
			}
			english, letters = english+spelled, letters+spelled
			continue
		}
		english, letters = english+latinSounds(p, true), letters+latinSounds(p, false)
	}
	if !latin { // a Russian word: only its capitals can be put right
		return t, len([]rune(t.plain)) >= 3
	}
	for _, s := range [][]rune{[]rune(squeeze(english)), []rune(squeeze(letters))} {
		if n := len(s); n >= 5 {
			t.sounds = append(t.sounds, s)
		} else if n >= 4 {
			t.exact = append(t.exact, s)
		}
	}
	return t, len(t.plain) >= 2
}

// termParts splits "SwiftUI", "Live Transcribe", "make-install" into words.
func termParts(s string) (out []string) {
	r := []rune(s)
	from := -1
	cut := func(to int) {
		if from >= 0 {
			out = append(out, string(r[from:to]))
		}
		from = -1
	}
	for i, c := range r {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) {
			cut(i)
			continue
		}
		if from >= 0 && (unicode.IsDigit(c) != unicode.IsDigit(r[i-1]) || unicode.IsUpper(c) && unicode.IsLower(r[i-1])) {
			cut(i)
		}
		if from < 0 {
			from = i
		}
	}
	cut(len(r))
	return
}

func plainLetters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

func isLatin(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }

// The sounds: а о у и э and consonants, in Russian letters.
var cyrToSound = strings.NewReplacer("ё", "о", "е", "э", "ы", "и", "й", "и", "ю", "иу", "я", "иа", "ь", "", "ъ", "", "щ", "ш")

func cyrSounds(s string) string { return cyrToSound.Replace(strings.ToLower(s)) }

// squeeze makes double sounds single.
func squeeze(s string) string {
	var out []rune
	for _, r := range s {
		if len(out) == 0 || out[len(out)-1] != r {
			out = append(out, r)
		}
	}
	return string(out)
}

var englishGroups = [][2]string{{"tion", "шэн"}, {"igh", "аи"}, {"tch", "ч"}, {"sch", "ск"}, {"sh", "ш"}, {"ch", "ч"}, {"ph", "ф"},
	{"th", "т"}, {"ck", "к"}, {"qu", "кв"}, {"wh", "в"}, {"ee", "и"}, {"ea", "и"}, {"oo", "у"}, {"ou", "ау"},
	{"ow", "оу"}, {"au", "о"}, {"aw", "о"}, {"ai", "эи"}, {"ay", "эи"}, {"ei", "эи"}, {"ey", "и"}, {"oa", "оу"},
	{"oi", "ои"}, {"oy", "ои"}, {"ew", "иу"}}

var soundOf = map[rune]string{'a': "а", 'b': "б", 'c': "к", 'd': "д", 'e': "э", 'f': "ф", 'g': "г", 'h': "х",
	'i': "и", 'j': "дж", 'k': "к", 'l': "л", 'm': "м", 'n': "н", 'o': "о", 'p': "п", 'q': "к", 'r': "р",
	's': "с", 't': "т", 'u': "у", 'v': "в", 'w': "в", 'x': "кс", 'y': "и", 'z': "з"}

func latinSounds(word string, english bool) string {
	w := strings.ToLower(word)
	vowel := func(i int) bool { return i >= 0 && i < len(w) && strings.IndexByte("aeiouy", w[i]) >= 0 }
	var b strings.Builder
next:
	for i := 0; i < len(w); {
		c := rune(w[i])
		if i == 0 && (strings.HasPrefix(w, "kn") || strings.HasPrefix(w, "wr")) {
			i++
			continue
		}
		if i > 0 && i == len(w)-1 && c == 'e' && !vowel(i-1) { // Claude, scale
			break
		}
		if english || strings.HasPrefix(w[i:], "sh") || strings.HasPrefix(w[i:], "ch") || strings.HasPrefix(w[i:], "ph") || strings.HasPrefix(w[i:], "ck") {
			for _, g := range englishGroups {
				if strings.HasPrefix(w[i:], g[0]) {
					b.WriteString(g[1])
					i += len(g[0])
					continue next
				}
			}
		}
		after := func(set string) bool { return i+1 < len(w) && strings.IndexByte(set, w[i+1]) >= 0 }
		// A vowel, one consonant and the silent e: scale, drive, code, tube.
		open := english && i+3 == len(w) && w[i+2] == 'e' && !vowel(i+1)
		switch {
		case c == 'c' && after("eiy"):
			b.WriteString("с")
		case english && c == 'g' && after("ey"):
			b.WriteString("дж")
		case open && c == 'a':
			b.WriteString("эи")
		case open && c == 'i':
			b.WriteString("аи")
		case open && c == 'o':
			b.WriteString("оу")
		case open && c == 'u':
			b.WriteString("иу")
		case english && c == 'u':
			b.WriteString("а") // hub
		default:
			if s, ok := soundOf[c]; ok {
				b.WriteString(s)
			} else {
				b.WriteRune(c) // a digit
			}
		}
		i++
	}
	return b.String()
}

const soundVowels = "аоуиэ"

// Sounds that are taken for one another, and how far apart they are.
var nearSounds = func() map[[2]rune]float64 {
	m := map[[2]rune]float64{}
	for p, c := range map[string]float64{"бп": .3, "дт": .3, "гк": .4, "зс": .2, "жш": .3, "вф": .2, "ву": .4, "ао": .3, "эи": .4, "эа": .3,
		"оу": .4, "аи": .6, "ау": .5, "эо": .5, "уи": .6, "ои": .6, "уэ": .6, "чш": .5, "цс": .3, "кх": .6} {
		r := []rune(p)
		m[[2]rune{r[0], r[1]}], m[[2]rune{r[1], r[0]}] = c, c
	}
	return m
}()

func soundDistance(a, b []rune, most float64) float64 {
	drop := func(r rune) float64 {
		if strings.ContainsRune(soundVowels, r) {
			return .5
		}
		return 1
	}
	row := make([]float64, len(b)+1)
	for j, r := range b {
		row[j+1] = row[j] + drop(r)
	}
	for _, x := range a {
		was := row[0]
		row[0] += drop(x)
		least := row[0]
		for j, y := range b {
			c := 0.0
			if x != y {
				var ok bool
				if c, ok = nearSounds[[2]rune{x, y}]; !ok {
					c = 1.2
				}
			}
			was, row[j+1] = row[j+1], min(was+c, row[j+1]+drop(x), row[j]+drop(y))
			least = min(least, row[j+1])
		}
		if least > most {
			return least
		}
	}
	return row[len(b)]
}

type textWord struct {
	from, to int
	plain    string
	latin    bool
	sounds   []string // as it is, and without a Russian ending
}

var russianEndings = []string{"ами", "ом", "ов", "ам", "ах", "ем", "ой", "а", "у", "е", "ы", "и", "ю", "я"}

func textWords(s string) (out []textWord) {
	from := -1
	cut := func(to int) {
		if from < 0 {
			return
		}
		w := textWord{from: from, to: to, plain: strings.ToLower(s[from:to])}
		w.latin = isLatin(rune(w.plain[0]))
		if !w.latin {
			w.sounds = []string{cyrSounds(w.plain)}
			for _, e := range russianEndings {
				if stem, ok := strings.CutSuffix(w.plain, e); ok && len(stem) >= 8 {
					w.sounds = append(w.sounds, cyrSounds(stem))
				}
			}
		}
		out = append(out, w)
		from = -1
	}
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if from < 0 {
				from = i
			}
		} else {
			cut(i)
		}
	}
	cut(len(s))
	return
}

// heardWords is some words of the text, one after another, as a term could be in them.
type heardWords struct {
	n     int
	plain string
	latin bool
	ends  [][]rune // the sounds, as they are and then without an ending
}

func joinWords(words []textWord) heardWords {
	h := heardWords{n: len(words), latin: true}
	stem := ""
	for i, w := range words {
		h.plain += w.plain
		h.latin = h.latin && w.latin
		sounds := w.sounds
		if w.latin {
			sounds = []string{latinSounds(w.plain, true)}
		}
		if i < len(words)-1 {
			stem += sounds[0]
			continue
		}
		for _, e := range sounds {
			if e = squeeze(stem + e); e != "" {
				h.ends = append(h.ends, []rune(e))
			}
		}
	}
	return h
}

// match tells how well these words are the term: 0 is exactly, -1 not at all.
func (t *soundTerm) match(h *heardWords) float64 {
	if h.plain == t.plain {
		return 0
	}
	if h.latin || h.n > t.words+1 {
		return -1
	}
	best := -1.0
	for i, heard := range h.ends {
		if i == 0 && slices.ContainsFunc(t.exact, func(x []rune) bool { return slices.Equal(x, heard) }) {
			return 0
		}
		cut := 0.0
		if i > 0 {
			cut = endingCost
		}
		for _, x := range t.sounds {
			most := soundSlack*float64(len(x)) - cut
			if math.Abs(float64(len(x)-len(heard)))*.5 > most {
				continue
			}
			// A long word may lose its first vowel ("левен лапс"), a short one is another word then.
			if len(x) < 8 && strings.ContainsRune(soundVowels, x[0]) != strings.ContainsRune(soundVowels, heard[0]) {
				continue
			}
			if d := soundDistance(x, heard, most); d <= most && (best < 0 || d+cut < best) {
				best = d + cut
			}
		}
	}
	return best
}

// Words that stand beside a term, not in it: "в кубернетисе".
var besides = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields("и в во с со к о об у а на не но по за из от до же бы то ну да я ты он мы вы") {
		m[w] = true
	}
	return m
}()

func fixSounds(s string, terms []soundTerm) string {
	if len(terms) == 0 {
		return s
	}
	longest := 0
	for _, t := range terms {
		longest = max(longest, t.words+1)
	}
	words := textWords(s)
	var b strings.Builder
	at := 0
	for i := 0; i < len(words); {
		var by *soundTerm
		n, best := 0, 0.0
		for j := i + 1; j <= len(words) && j-i <= longest; j++ {
			if j > i+1 {
				if gap := s[words[j-2].to:words[j-1].from]; gap != " " && gap != "-" || besides[words[i].plain] {
					break
				}
				if besides[words[j-1].plain] {
					continue
				}
			}
			h := joinWords(words[i:j])
			for k := range terms {
				if d := terms[k].match(&h); d >= 0 && (by == nil || d < best || d == best && j-i > n) {
					by, n, best = &terms[k], j-i, d
				}
			}
		}
		if by == nil {
			i++
			continue
		}
		b.WriteString(s[at:words[i].from])
		b.WriteString(by.write)
		at = words[i+n-1].to
		i += n
	}
	b.WriteString(s[at:])
	return b.String()
}
