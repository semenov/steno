package main

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	vkWordRe      = regexp.MustCompile(`[\p{L}\p{N}_]+`)
	vkFactTokenRe = regexp.MustCompile(`[0-9]+(?:[.,:/-][0-9]+)*|[\p{L}\p{N}_]+`)
	vkNumRe       = regexp.MustCompile(`^[0-9]+(?:[.,:/-][0-9]+)*$`)
	vkThinkRe     = regexp.MustCompile(`(?s)<think>.*?</think>`)
	vkImmediateRe = regexp.MustCompile(`([\p{L}\p{N}_]+(?:\s+[\p{L}\p{N}_]+){0,4})(\s*[,—–-]\s*)([\p{L}\p{N}_]+(?:\s+[\p{L}\p{N}_]+){0,3})`)
)

var vkFactWords = map[string]bool{
	"не": true, "нет": true, "ни": true, "нельзя": true, "без": true,
	"если": true, "только": true, "никогда": true, "возможно": true, "наверное": true,
}

var vkLetterNames = strings.Fields(
	"эй би си ди и эф джи эйч ай джей кей эл эм эн оу пи кью ар эс ти ю ви даблю экс уай зет",
)

var vkCyrSounds = map[rune]string{
	'а': "a", 'о': "a", 'я': "a",
	'е': "e", 'ё': "e", 'э': "e",
	'и': "i", 'ы': "i", 'й': "i",
	'у': "u", 'ю': "u",
	'б': "p", 'п': "p",
	'в': "f", 'ф': "f",
	'г': "k", 'к': "k",
	'д': "t", 'т': "t",
	'ж': "s", 'ш': "s", 'щ': "s", 'з': "s", 'с': "s",
	'ч': "c", 'ц': "ts", 'х': "h",
	'л': "l", 'м': "m", 'н': "n", 'р': "r",
	'ъ': "", 'ь': "",
}

var vkLatDigraphs = []struct{ old, new string }{
	{"sch", "s"}, {"sh", "s"}, {"ch", "c"}, {"zh", "s"}, {"ph", "f"},
	{"th", "t"}, {"ck", "k"}, {"qu", "kf"}, {"gh", "k"}, {"kh", "h"},
	{"oo", "u"}, {"ee", "i"}, {"ea", "i"}, {"ou", "u"}, {"au", "a"},
	{"ce", "se"}, {"ci", "si"}, {"cy", "si"},
}

var vkLatChars = map[byte]byte{
	'o': 'a', 'y': 'i', 'w': 'f', 'v': 'f', 'b': 'p',
	'g': 'k', 'c': 'k', 'q': 'k', 'd': 't', 'z': 's', 'j': 's',
}

func vkWords(text string) []string {
	norm := strings.ReplaceAll(strings.ToLower(text), "ё", "е")
	return vkWordRe.FindAllString(norm, -1)
}

func vkExtractFacts(text string) []string {
	tokens := vkFactTokenRe.FindAllString(strings.ToLower(text), -1)
	var out []string
	for _, tok := range tokens {
		if (len(tok) > 0 && tok[0] >= '0' && tok[0] <= '9') || vkFactWords[tok] {
			out = append(out, tok)
		}
	}
	return out
}

func vkIsFactWord(w string) bool {
	return vkFactWords[w] || vkNumRe.MatchString(w)
}

func vkHasFact(text string) bool {
	return len(vkExtractFacts(text)) > 0
}

func vkIsASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func vkIsASCIIAlpha(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func vkCollapseRunes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var prev rune
	first := true
	for _, r := range s {
		if first || r != prev {
			b.WriteRune(r)
			prev = r
			first = false
		}
	}
	return b.String()
}

func vkPhoneticWord(w string) string {
	if w == "" {
		return ""
	}
	var out string
	if vkIsASCIIAlpha(w) {
		for _, d := range vkLatDigraphs {
			w = strings.ReplaceAll(w, d.old, d.new)
		}
		w = strings.ReplaceAll(w, "x", "ks")
		if len(w) > 3 && strings.HasSuffix(w, "e") {
			w = w[:len(w)-1]
		}
		buf := make([]byte, len(w))
		for i := 0; i < len(w); i++ {
			if rep, ok := vkLatChars[w[i]]; ok {
				buf[i] = rep
			} else {
				buf[i] = w[i]
			}
		}
		out = string(buf)
	} else {
		var b strings.Builder
		b.Grow(len(w))
		for _, r := range w {
			if rep, ok := vkCyrSounds[r]; ok {
				b.WriteString(rep)
			} else {
				b.WriteRune(r)
			}
		}
		out = b.String()
	}
	return vkCollapseRunes(out)
}

func vkPhonetic(s string) string {
	toks := vkWordRe.FindAllString(strings.ToLower(s), -1)
	var b strings.Builder
	for _, w := range toks {
		b.WriteString(vkPhoneticWord(w))
	}
	return b.String()
}

func vkIsAcronym(tok string) bool {
	if len(tok) < 2 || len(tok) > 5 {
		return false
	}
	for i := 0; i < len(tok); i++ {
		if tok[i] < 'A' || tok[i] > 'Z' {
			return false
		}
	}
	return true
}

func vkSpellAcronyms(s string) string {
	return vkWordRe.ReplaceAllStringFunc(s, func(tok string) string {
		if !vkIsAcronym(tok) {
			return tok
		}
		var b strings.Builder
		for i := 0; i < len(tok); i++ {
			b.WriteString(vkLetterNames[tok[i]-'A'])
		}
		return b.String()
	})
}

// seqMatcher implements Python's difflib.SequenceMatcher(..., autojunk=False).
type seqBlock struct {
	a, b, size int
}

type seqOpcode struct {
	tag          string
	i1, i2, j1, j2 int
}

type seqMatcher[T comparable] struct {
	a, b []T
	b2j  map[T][]int
}

func newSeqMatcher[T comparable](a, b []T) *seqMatcher[T] {
	b2j := make(map[T][]int, len(b))
	for i, elt := range b {
		b2j[elt] = append(b2j[elt], i)
	}
	return &seqMatcher[T]{a: a, b: b, b2j: b2j}
}

func (m *seqMatcher[T]) findLongestMatch(alo, ahi, blo, bhi int) (besti, bestj, bestsize int) {
	besti, bestj = alo, blo
	j2len := map[int]int{}
	for i := alo; i < ahi; i++ {
		newj2len := map[int]int{}
		for _, j := range m.b2j[m.a[i]] {
			if j < blo {
				continue
			}
			if j >= bhi {
				break
			}
			k := j2len[j-1] + 1
			newj2len[j] = k
			if k > bestsize {
				besti, bestj, bestsize = i-k+1, j-k+1, k
			}
		}
		j2len = newj2len
	}
	return besti, bestj, bestsize
}

func (m *seqMatcher[T]) matchingBlocks() []seqBlock {
	queue := [][4]int{{0, len(m.a), 0, len(m.b)}}
	var matching []seqBlock
	for len(queue) > 0 {
		last := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		alo, ahi, blo, bhi := last[0], last[1], last[2], last[3]
		i, j, k := m.findLongestMatch(alo, ahi, blo, bhi)
		if k > 0 {
			matching = append(matching, seqBlock{i, j, k})
			if alo < i && blo < j {
				queue = append(queue, [4]int{alo, i, blo, j})
			}
			if i+k < ahi && j+k < bhi {
				queue = append(queue, [4]int{i + k, ahi, j + k, bhi})
			}
		}
	}
	sort.Slice(matching, func(x, y int) bool {
		if matching[x].a != matching[y].a {
			return matching[x].a < matching[y].a
		}
		return matching[x].b < matching[y].b
	})
	var nonAdj []seqBlock
	i1, j1, k1 := 0, 0, 0
	for _, blk := range matching {
		if i1+k1 == blk.a && j1+k1 == blk.b {
			k1 += blk.size
		} else {
			if k1 > 0 {
				nonAdj = append(nonAdj, seqBlock{i1, j1, k1})
			}
			i1, j1, k1 = blk.a, blk.b, blk.size
		}
	}
	if k1 > 0 {
		nonAdj = append(nonAdj, seqBlock{i1, j1, k1})
	}
	nonAdj = append(nonAdj, seqBlock{len(m.a), len(m.b), 0})
	return nonAdj
}

func (m *seqMatcher[T]) ratio() float64 {
	total := len(m.a) + len(m.b)
	if total == 0 {
		return 1.0
	}
	matches := 0
	for _, blk := range m.matchingBlocks() {
		matches += blk.size
	}
	return 2.0 * float64(matches) / float64(total)
}

func (m *seqMatcher[T]) opcodes() []seqOpcode {
	var ops []seqOpcode
	i, j := 0, 0
	for _, blk := range m.matchingBlocks() {
		tag := ""
		if i < blk.a && j < blk.b {
			tag = "replace"
		} else if i < blk.a {
			tag = "delete"
		} else if j < blk.b {
			tag = "insert"
		}
		if tag != "" {
			ops = append(ops, seqOpcode{tag, i, blk.a, j, blk.b})
		}
		i, j = blk.a+blk.size, blk.b+blk.size
		if blk.size > 0 {
			ops = append(ops, seqOpcode{"equal", blk.a, i, blk.b, j})
		}
	}
	return ops
}

func vkSimilar(a, b string) float64 {
	pa, pb := []rune(vkPhonetic(a)), []rune(vkPhonetic(b))
	if len(pa) == 0 && len(pb) == 0 {
		return 1.0
	}
	score := newSeqMatcher(pa, pb).ratio()
	sb := vkSpellAcronyms(b)
	if sb != b {
		if r := newSeqMatcher(pa, []rune(vkPhonetic(sb))).ratio(); r > score {
			score = r
		}
	}
	sa := vkSpellAcronyms(a)
	if sa != a {
		if r := newSeqMatcher([]rune(vkPhonetic(sa)), pb).ratio(); r > score {
			score = r
		}
	}
	return score
}

func vkReplaceCase(part string, atStart bool, oldToken string) string {
	clean := strings.TrimRight(part, ".")
	if clean == "" {
		return clean
	}
	if atStart {
		return clean
	}
	if oldToken != "" {
		r, _ := utf8.DecodeRuneInString(oldToken)
		if unicode.IsUpper(r) {
			return clean
		}
	}
	// Preserve proper nouns / acronyms / Latin names like DeepSeek, GitHub, Паше.
	firstWord := vkWordRe.FindString(clean)
	if firstWord != "" {
		fwRunes := []rune(firstWord)
		for _, ch := range fwRunes[1:] {
			if unicode.IsUpper(ch) {
				return clean
			}
		}
		if vkIsASCII(firstWord) && unicode.IsUpper(fwRunes[0]) {
			return clean
		}
	}
	r, sz := utf8.DecodeRuneInString(clean)
	return string(unicode.ToLower(r)) + clean[sz:]
}

func vkIsAllLower(s string) bool {
	hasCased := false
	for _, r := range s {
		if unicode.IsUpper(r) || unicode.IsTitle(r) {
			return false
		}
		if unicode.IsLower(r) {
			hasCased = true
		}
	}
	return hasCased
}

type vkMatchCand struct {
	startTok, endTok int
	charStart        int
	charEnd          int
	repl             string
	score            float64
}

func vkBestSentenceMatch(partJ, partI string, patch []string, accepted bool, proposed string) (string, *vkMatchCand) {
	old := vkWords(partJ)
	n := len(patch)
	if len(old) == 0 {
		return "", nil
	}
	tokens := vkWordRe.FindAllStringIndex(partJ, -1)
	partWords := vkWordRe.FindAllString(partI, -1)

	// Exact match first: an identical earlier phrase is ambiguous (may be intentional repeat).
	for k := 0; k <= len(old)-n; k++ {
		if slices.Equal(old[k:k+n], patch) {
			return "exact", nil
		}
	}

	var cands []vkMatchCand

	// 1. Single-word delayed correction (e.g. "яшик" -> "ящик", "дип сик" -> "DeepSeek").
	if n == 1 {
		w := patch[0]
		if utf8.RuneCountInString(w) >= 4 {
			for _, width := range []int{1, 2} {
				for k := 0; k <= len(old)-width; k++ {
					span := old[k : k+width]
					hasFact := false
					for _, x := range span {
						if vkIsFactWord(x) {
							hasFact = true
							break
						}
					}
					if hasFact {
						continue
					}
					if width == 1 && min(utf8.RuneCountInString(span[0]), utf8.RuneCountInString(w)) < 4 {
						continue
					}
					joinedSpan := strings.Join(span, " ")
					if len(old) == width && (!accepted || strings.Contains(proposed, " "+joinedSpan+" ")) {
						continue
					}
					sim := vkSimilar(joinedSpan, partWords[0])
					if width == 2 && sim <= max(vkSimilar(span[0], partWords[0]), vkSimilar(span[1], partWords[0])) {
						continue
					}
					thresh := 0.82
					if width == 2 {
						thresh = 0.90
					}
					if sim >= thresh {
						if !accepted && sim < 0.90 {
							continue
						}
						repl := vkReplaceCase(partI, k == 0, partJ[tokens[k][0]:tokens[k][1]])
						cands = append(cands, vkMatchCand{
							startTok: k, endTok: k + width,
							charStart: tokens[k][0], charEnd: tokens[k+width-1][1],
							repl: repl, score: sim,
						})
					}
				}
			}
		}
	}

	// 2. Multi-word correction with different token count or >=2 changed words.
	if n >= 2 {
		for _, width := range []int{n - 1, n + 1, n} {
			if width < 1 || width > len(old) {
				continue
			}
			for k := 0; k <= len(old)-width; k++ {
				span := old[k : k+width]
				if width == n {
					diffs := 0
					for idx := range span {
						if span[idx] != patch[idx] {
							diffs++
						}
					}
					if diffs < 2 {
						continue
					}
				}
				hasFact := false
				for _, x := range span {
					if vkIsFactWord(x) {
						hasFact = true
						break
					}
				}
				if hasFact {
					continue
				}
				joinedSpan := strings.Join(span, " ")
				if len(old) == width && (!accepted || strings.Contains(proposed, " "+joinedSpan+" ")) {
					continue
				}
				sim := vkSimilar(joinedSpan, partI)
				if width > n && sim <= max(vkSimilar(strings.Join(span[1:], " "), partI), vkSimilar(strings.Join(span[:len(span)-1], " "), partI)) {
					continue
				}
				thresh := 0.94
				if width == n {
					thresh = 0.88
				}
				if sim >= thresh && (accepted || sim >= 0.95) {
					if accepted && strings.Contains(proposed, " "+joinedSpan+" ") && sim < 0.95 {
						continue
					}
					repl := vkReplaceCase(partI, k == 0, partJ[tokens[k][0]:tokens[k][1]])
					cands = append(cands, vkMatchCand{
						startTok: k, endTok: k + width,
						charStart: tokens[k][0], charEnd: tokens[k+width-1][1],
						repl: repl, score: sim,
					})
				}
			}
		}

		// 3. Same-length phrase differing in exactly 1 word with anchor words around it.
		if len(old) >= n {
			for k := 0; k <= len(old)-n; k++ {
				span := old[k : k+n]
				var changes []int
				for p := 0; p < n; p++ {
					if patch[p] != span[p] {
						changes = append(changes, p)
					}
				}
				if len(changes) != 1 {
					continue
				}
				p := changes[0]
				a, b := span[p], patch[p]
				if min(utf8.RuneCountInString(a), utf8.RuneCountInString(b)) < 4 {
					continue
				}
				sim := vkSimilar(a, partWords[p])
				anchorLen := 0
				for _, x := range span {
					anchorLen += utf8.RuneCountInString(x)
				}
				anchorLen -= utf8.RuneCountInString(a)
				minSim := 0.72
				if n >= 3 && anchorLen >= 7 && len(old) > n {
					minSim = 0.62
				}
				if sim < minSim {
					continue
				}
				if vkIsFactWord(a) || anchorLen < 4 {
					continue
				}
				joinedSpan := strings.Join(span, " ")
				if (len(old) == n || sim < minSim) && (!accepted || strings.Contains(proposed, " "+joinedSpan+" ")) {
					continue
				}
				targetStart, targetEnd := tokens[k+p][0], tokens[k+p][1]
				targetStr := partJ[targetStart:targetEnd]
				replacement := partWords[p]
				rFirst, _ := utf8.DecodeRuneInString(replacement)
				if p == 0 && k > 0 && vkIsAllLower(targetStr) && !(vkIsASCII(replacement) && unicode.IsUpper(rFirst)) {
					replacement = strings.ToLower(replacement)
				}
				cands = append(cands, vkMatchCand{
					startTok: k, endTok: k + n,
					charStart: targetStart, charEnd: targetEnd,
					repl: replacement, score: sim,
				})
			}
		}
	}

	if len(cands) == 0 {
		return "", nil
	}

	// Deduplicate overlapping spans: keep the highest-scoring candidate per overlapping cluster.
	sort.SliceStable(cands, func(x, y int) bool {
		if cands[x].score != cands[y].score {
			return cands[x].score > cands[y].score
		}
		return (cands[x].endTok - cands[x].startTok) > (cands[y].endTok - cands[y].startTok)
	})
	var kept []vkMatchCand
	for _, c := range cands {
		overlaps := false
		for _, k := range kept {
			if !(c.endTok <= k.startTok || c.startTok >= k.endTok) {
				overlaps = true
				break
			}
		}
		if !overlaps {
			kept = append(kept, c)
		}
	}
	if len(kept) > 1 {
		return "multi", nil
	}
	res := kept[0]
	return "match", &res
}

func vkRepairImmediate(text string) string {
	matches := vkImmediateRe.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var out strings.Builder
	last := 0
	for _, m := range matches {
		out.WriteString(text[last:m[0]])
		full := text[m[0]:m[1]]
		left := text[m[2]:m[3]]
		right := text[m[6]:m[7]]
		out.WriteString(vkRepairImmediateMatch(full, left, right))
		last = m[1]
	}
	out.WriteString(text[last:])
	return out.String()
}

func vkRepairImmediateMatch(full, left, right string) string {
	ltoks := vkWordRe.FindAllStringIndex(left, -1)
	rtoks := vkWordRe.FindAllStringIndex(right, -1)
	rw := vkWords(right)
	if len(rw) == 0 || vkHasFact(right) {
		return full
	}
	for rlen := len(rtoks); rlen >= 1; rlen-- {
		rSub := right[:rtoks[rlen-1][1]]
		rWords := vkWords(rSub)
		if utf8.RuneCountInString(strings.Join(rWords, "")) < 4 || vkHasFact(rSub) {
			continue
		}
		for _, llen := range []int{rlen, rlen + 1, rlen - 1} {
			if llen < 1 || llen > len(ltoks) {
				continue
			}
			lStart := ltoks[len(ltoks)-llen][0]
			lSub := left[lStart:]
			lWords := vkWords(lSub)
			if slices.Equal(lWords, rWords) {
				return full // identical repeat (e.g. "очень, очень") — keep!
			}
			if vkHasFact(lSub) || utf8.RuneCountInString(strings.Join(lWords, "")) < 4 {
				continue
			}
			sim := vkSimilar(lSub, rSub)
			if llen > rlen && sim <= vkSimilar(left[ltoks[len(ltoks)-llen+1][0]:], rSub) {
				continue
			}
			if sim >= 0.90 {
				prefix := left[:lStart]
				repl := rSub
				lFirst, _ := utf8.DecodeRuneInString(lSub)
				rFirst, rSz := utf8.DecodeRuneInString(repl)
				if prefix == "" && unicode.IsUpper(lFirst) && unicode.IsLower(rFirst) {
					repl = string(unicode.ToUpper(rFirst)) + repl[rSz:]
				}
				tail := right[rtoks[rlen-1][1]:]
				return prefix + repl + tail
			}
		}
	}
	return full
}

// vkSplitSentences splits on whitespace immediately following '.', '!', '?', or '…'.
func vkSplitSentences(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return []string{""}
	}
	var parts []string
	start := 0
	for i := 0; i < len(s); {
		r, sz := utf8.DecodeRuneInString(s[i:])
		next := i + sz
		if (r == '.' || r == '!' || r == '?' || r == '…') && next < len(s) {
			nr, nsz := utf8.DecodeRuneInString(s[next:])
			if unicode.IsSpace(nr) {
				parts = append(parts, s[start:next])
				wsEnd := next + nsz
				for wsEnd < len(s) {
					wr, wsz := utf8.DecodeRuneInString(s[wsEnd:])
					if !unicode.IsSpace(wr) {
						break
					}
					wsEnd += wsz
				}
				start = wsEnd
				i = wsEnd
				continue
			}
		}
		i = next
	}
	parts = append(parts, s[start:])
	return parts
}

func vkRepair(text, answer string) (string, [][]string) {
	parts := vkSplitSentences(text)
	proposed := " " + strings.Join(vkWords(answer), " ") + " "
	var consumed [][]string
	for i, part := range parts {
		patch := vkWords(part)
		n := len(patch)
		if n < 1 || n > 10 || strings.HasSuffix(part, "!") || strings.HasSuffix(part, "?") || strings.HasSuffix(part, "…") || strings.HasSuffix(part, "..") {
			continue
		}
		if vkHasFact(part) {
			continue
		}
		accepted := strings.Contains(proposed, " "+strings.Join(patch, " ")+" ")
		type sentMatch struct {
			j    int
			cand *vkMatchCand
		}
		var matches []sentMatch
		ambiguous := false
		for j := max(0, i-6); j < i; j++ {
			if parts[j] == "" {
				continue
			}
			kind, info := vkBestSentenceMatch(parts[j], part, patch, accepted, proposed)
			if kind == "exact" || kind == "multi" {
				ambiguous = true
				break
			}
			if kind == "match" {
				matches = append(matches, sentMatch{j, info})
			}
		}
		if !ambiguous && len(matches) == 1 {
			m := matches[0]
			parts[m.j] = parts[m.j][:m.cand.charStart] + m.cand.repl + parts[m.j][m.cand.charEnd:]
			parts[i] = ""
			consumed = append(consumed, patch)
		}
	}
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	out := vkRepairImmediate(strings.Join(kept, " "))
	return out, consumed
}

func vkTrimConsumedTail(answer string, consumed [][]string) string {
	if len(consumed) == 0 {
		return answer
	}
	parts := vkSplitSentences(answer)
	for idx := len(consumed) - 1; idx >= 0; idx-- {
		patch := consumed[idx]
		if len(parts) > 1 && slices.Equal(vkWords(parts[len(parts)-1]), patch) {
			earlier := " " + strings.Join(vkWords(strings.Join(parts[:len(parts)-1], " ")), " ") + " "
			if strings.Contains(earlier, " "+strings.Join(patch, " ")+" ") {
				parts = parts[:len(parts)-1]
			}
		}
	}
	return strings.Join(parts, " ")
}

func vkCleanAnswer(answer string) string {
	answer = strings.TrimSpace(vkThinkRe.ReplaceAllString(answer, ""))
	answer = strings.TrimPrefix(answer, "<текст>")
	answer = strings.TrimSuffix(answer, "</текст>")
	return strings.TrimSpace(answer)
}

// checkedProofread permits punctuation and small, similar-sounding substitutions (including
// cross-alphabet terms like гитхаб -> GitHub). It rejects answers to questions, lost thoughts,
// invented words, changed facts/numbers/negations, and deleted emphatic repetitions.
func checkedProofread(raw, answer string) string {
	answer = vkCleanAnswer(answer)
	base, consumed := vkRepair(raw, answer)
	cand := vkTrimConsumedTail(answer, consumed)
	a, b := vkWords(base), vkWords(cand)
	if len(b) == 0 || !slices.Equal(vkExtractFacts(base), vkExtractFacts(cand)) {
		return base
	}
	for _, mark := range []string{"...", "…", "!", "?"} {
		if strings.HasSuffix(base, mark) && !strings.HasSuffix(cand, mark) {
			return base
		}
	}
	candTokens := vkWordRe.FindAllString(cand, -1)
	for _, op := range newSeqMatcher(a, b).opcodes() {
		if op.tag == "equal" {
			continue
		}
		if op.tag != "replace" || max(op.i2-op.i1, op.j2-op.j1) > 4 {
			return base
		}
		rawSlice := strings.Join(a[op.i1:op.i2], " ")
		var candSlice string
		if op.j2 <= len(candTokens) {
			candSlice = strings.Join(candTokens[op.j1:op.j2], " ")
		} else {
			candSlice = strings.Join(b[op.j1:op.j2], " ")
		}
		if vkSimilar(rawSlice, candSlice) < 0.62 {
			return base
		}
	}
	return cand
}
