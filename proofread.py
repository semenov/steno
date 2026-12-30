"""Offline VoiceKey proofreader. Reads JSON requests line-by-line from stdin.
No credentials, chat history, or network access."""
import json
import os
import re
import sys
from difflib import SequenceMatcher

WORD = re.compile(r"\w+")
FACT = re.compile(
    r"\d+(?:[.,:/-]\d+)*|\b(?:не|нет|ни|нельзя|без|если|только|никогда|возможно|наверное)\b"
)
THINK_RE = re.compile(r"<think>.*?</think>", re.S)
ACRONYM_RE = re.compile(r"\b[A-Z]{2,5}\b")

LETTER_NAMES = (
    "эй би си ди и эф джи эйч ай джей кей эл эм эн оу пи кью ар эс ти ю ви даблю экс уай зет"
).split()

CYR_SOUNDS = {
    "а": "a", "о": "a", "я": "a",
    "е": "e", "ё": "e", "э": "e",
    "и": "i", "ы": "i", "й": "i",
    "у": "u", "ю": "u",
    "б": "p", "п": "p",
    "в": "f", "ф": "f",
    "г": "k", "к": "k",
    "д": "t", "т": "t",
    "ж": "s", "ш": "s", "щ": "s", "з": "s", "с": "s",
    "ч": "c", "ц": "ts", "х": "h",
    "л": "l", "м": "m", "н": "n", "р": "r",
    "ъ": "", "ь": "",
}

LAT_DIGRAPHS = (
    ("sch", "s"), ("sh", "s"), ("ch", "c"), ("zh", "s"), ("ph", "f"),
    ("th", "t"), ("ck", "k"), ("qu", "kf"), ("gh", "k"), ("kh", "h"),
    ("oo", "u"), ("ee", "i"), ("ea", "i"), ("ou", "u"), ("au", "a"),
    ("ce", "se"), ("ci", "si"), ("cy", "si"),
)
LAT_CHARS = str.maketrans({
    "o": "a", "y": "i", "w": "f", "v": "f", "b": "p",
    "g": "k", "c": "k", "q": "k", "d": "t", "z": "s", "j": "s",
})


def words(text):
    return WORD.findall(text.lower().replace("ё", "е"))


def _phonetic_word(w):
    if not w:
        return ""
    if w.isascii() and w.isalpha():
        for old, new in LAT_DIGRAPHS:
            w = w.replace(old, new)
        w = w.replace("x", "ks")
        if len(w) > 3 and w.endswith("e"):
            w = w[:-1]
        out = w.translate(LAT_CHARS)
    else:
        out = "".join(CYR_SOUNDS.get(ch, ch) for ch in w)
    return re.sub(r"(.)\1+", r"\1", out)


def phonetic(s):
    return "".join(_phonetic_word(w) for w in WORD.findall(s.lower()))


def _spell_acronyms(s):
    return ACRONYM_RE.sub(lambda m: "".join(LETTER_NAMES[ord(c) - 65] for c in m.group(0)), s)


def similar(a, b):
    pa, pb = phonetic(a), phonetic(b)
    if not pa and not pb:
        return 1.0
    score = SequenceMatcher(None, pa, pb, autojunk=False).ratio()
    sb = _spell_acronyms(b)
    if sb != b:
        score = max(score, SequenceMatcher(None, pa, phonetic(sb), autojunk=False).ratio())
    sa = _spell_acronyms(a)
    if sa != a:
        score = max(score, SequenceMatcher(None, phonetic(sa), pb, autojunk=False).ratio())
    return score


def _replace_case(part, at_start, old_token):
    clean = part.rstrip(".")
    if not clean:
        return clean
    if at_start or (old_token and old_token[0].isupper()):
        return clean
    # Preserve proper nouns / acronyms / Latin names like DeepSeek, GitHub, Паше
    first_word = WORD.findall(clean)[0] if WORD.findall(clean) else ""
    if any(ch.isupper() for ch in first_word[1:]) or (first_word.isascii() and first_word[:1].isupper()):
        return clean
    return clean[0].lower() + clean[1:]


def _best_sentence_match(part_j, part_i, patch, accepted, proposed):
    """Find candidate replacement(s) for `patch` inside `part_j`.
    Returns ('exact', None), ('match', (start, end, replacement, score)), or ('multi', None) or (None, None)."""
    old = words(part_j)
    n = len(patch)
    if not old:
        return None, None
    tokens = list(WORD.finditer(part_j))
    part_words = WORD.findall(part_i)

    # Check exact match first: an identical earlier phrase is ambiguous (may be intentional repeat).
    for k in range(len(old) - n + 1):
        if old[k:k + n] == patch:
            return "exact", None

    # Collect all scored candidates (start_tok, end_tok, char_start, char_end, replacement, score)
    cands = []

    # 1. Single-word delayed correction (e.g. "яшик" -> "ящик", "дип сик" -> "DeepSeek")
    if n == 1:
        w = patch[0]
        if len(w) >= 4:
            for width in (1, 2):
                for k in range(len(old) - width + 1):
                    span = old[k:k + width]
                    if any(FACT.fullmatch(x) for x in span):
                        continue
                    if width == 1 and min(len(span[0]), len(w)) < 4:
                        continue
                    if len(old) == width and (not accepted or " " + " ".join(span) + " " in proposed):
                        continue
                    sim = similar(" ".join(span), part_words[0])
                    if width == 2 and sim <= max(similar(span[0], part_words[0]), similar(span[1], part_words[0])):
                        continue
                    thresh = 0.82 if width == 1 else 0.90
                    if sim >= thresh:
                        # If not confirmed by model, require strong phonetic match (>=0.90)
                        if not accepted and sim < 0.90:
                            continue
                        repl = _replace_case(part_i, k == 0, part_j[tokens[k].start():tokens[k].end()])
                        cands.append((k, k + width, tokens[k].start(), tokens[k + width - 1].end(), repl, sim))

    # 2. Multi-word correction with different token count or >=2 changed words
    if n >= 2:
        for width in (n - 1, n + 1, n):
            if width < 1 or width > len(old):
                continue
            for k in range(len(old) - width + 1):
                span = old[k:k + width]
                if width == n and sum(x != y for x, y in zip(span, patch)) < 2:
                    continue
                if any(FACT.fullmatch(x) for x in span):
                    continue
                if len(old) == width and (not accepted or " " + " ".join(span) + " " in proposed):
                    continue
                sim = similar(" ".join(span), part_i)
                if width > n and sim <= max(similar(" ".join(span[1:]), part_i), similar(" ".join(span[:-1]), part_i)):
                    continue
                thresh = 0.88 if width == n else 0.94
                if sim >= thresh and (accepted or sim >= 0.95):
                    if accepted and " " + " ".join(span) + " " in proposed and sim < 0.95:
                        continue
                    repl = _replace_case(part_i, k == 0, part_j[tokens[k].start():tokens[k].end()])
                    cands.append((k, k + width, tokens[k].start(), tokens[k + width - 1].end(), repl, sim))

        # 3. Same-length phrase differing in exactly 1 word with anchor words around it
        if len(old) >= n:
            for k in range(len(old) - n + 1):
                span = old[k:k + n]
                changes = [p for p in range(n) if patch[p] != span[p]]
                if len(changes) != 1:
                    continue
                p = changes[0]
                a, b = span[p], patch[p]
                if min(len(a), len(b)) < 4:
                    continue
                sim = similar(a, part_words[p])
                anchor_len = sum(map(len, span)) - len(a)
                min_sim = 0.62 if (n >= 3 and anchor_len >= 7 and len(old) > n) else 0.72
                if sim < min_sim:
                    continue
                if FACT.fullmatch(a) or anchor_len < 4:
                    continue
                if (len(old) == n or sim < min_sim) and (not accepted or " " + " ".join(span) + " " in proposed):
                    continue
                target = tokens[k + p]
                replacement = part_words[p]
                if p == 0 and k and target[0].islower() and not (
                    replacement.isascii() and replacement[:1].isupper()
                ):
                    replacement = replacement.lower()
                cands.append((k, k + n, target.start(), target.end(), replacement, sim))

    if not cands:
        return None, None

    # Deduplicate overlapping spans: keep the highest-scoring candidate per overlapping cluster.
    cands.sort(key=lambda c: (-c[5], -(c[1] - c[0])))
    kept = []
    for c in cands:
        if any(not (c[1] <= k[0] or c[0] >= k[1]) for k in kept):
            continue
        kept.append(c)

    if len(kept) > 1:
        return "multi", None
    _, _, start, end, repl, score = kept[0]
    return "match", (start, end, repl, score)


def _repair_immediate(text):
    """Handle immediate same-sentence mishearing corrections like
    'в почтовый яшик, почтовый ящик.' -> 'в почтовый ящик.'
    Never removes identical emphatic repeats like 'очень, очень'."""
    pattern = re.compile(r"([\w]+(?:\s+[\w]+){0,4})(\s*[,—–-]\s*)([\w]+(?:\s+[\w]+){0,3})")

    def sub(m):
        left, sep, right = m.group(1), m.group(2), m.group(3)
        ltoks = list(WORD.finditer(left))
        rtoks = list(WORD.finditer(right))
        rw = words(right)
        if not rw or FACT.search(right.lower()):
            return m.group(0)
        # Try matching a prefix of `right` (length rlen) against a suffix of `left` (length llen).
        for rlen in range(len(rtoks), 0, -1):
            r_sub = right[:rtoks[rlen - 1].end()]
            r_words = words(r_sub)
            if len("".join(r_words)) < 4 or FACT.search(r_sub.lower()):
                continue
            for llen in (rlen, rlen + 1, rlen - 1):
                if llen < 1 or llen > len(ltoks):
                    continue
                l_start = ltoks[len(ltoks) - llen].start()
                l_sub = left[l_start:]
                l_words = words(l_sub)
                if l_words == r_words:
                    return m.group(0)  # identical repeat (e.g. "очень, очень") — keep!
                if FACT.search(l_sub.lower()) or len("".join(l_words)) < 4:
                    continue
                sim = similar(l_sub, r_sub)
                if llen > rlen and sim <= similar(left[ltoks[len(ltoks) - llen + 1].start():], r_sub):
                    continue
                if sim >= 0.90:
                    prefix = left[:l_start]
                    repl = r_sub
                    if not prefix and l_sub[0].isupper() and repl[0].islower():
                        repl = repl[0].upper() + repl[1:]
                    tail = right[rtoks[rlen - 1].end():]
                    return prefix + repl + tail
        return m.group(0)

    return pattern.sub(sub, text)


def repair(text, answer):
    """Apply deterministic delayed and immediate self-correction when unambiguous.
    Returns (repaired_text, consumed_patches)."""
    parts = re.split(r"(?<=[.!?…])\s+", text.strip())
    proposed = " " + " ".join(words(answer)) + " "
    consumed = []
    for i, part in enumerate(parts):
        patch = words(part)
        n = len(patch)
        if not 1 <= n <= 10 or part.endswith(("!", "?", "…", "..")):
            continue
        if FACT.search(part.lower()):
            continue
        accepted = " " + " ".join(patch) + " " in proposed
        matches = []
        ambiguous = False
        for j in range(max(0, i - 6), i):
            if not parts[j]:
                continue
            kind, info = _best_sentence_match(parts[j], part, patch, accepted, proposed)
            if kind in ("exact", "multi"):
                ambiguous = True
                break
            if kind == "match":
                matches.append((j, *info))
        if not ambiguous and len(matches) == 1:
            j, start, end, replacement, _ = matches[0]
            parts[j] = parts[j][:start] + replacement + parts[j][end:]
            parts[i] = ""
            consumed.append(patch)
    out = " ".join(filter(None, parts))
    out = _repair_immediate(out)
    return out, consumed


def _trim_consumed_tail(answer, consumed):
    """If `repair` removed a trailing self-correction fragment that the model fixed in-place
    but forgot to delete from the end of `answer`, trim that trailing fragment from `answer`."""
    if not consumed:
        return answer
    parts = re.split(r"(?<=[.!?…])\s+", answer.strip())
    for patch in reversed(consumed):
        if len(parts) > 1 and words(parts[-1]) == patch:
            earlier = " " + " ".join(words(" ".join(parts[:-1]))) + " "
            if " " + " ".join(patch) + " " in earlier:
                parts.pop()
    return " ".join(parts)


def clean_answer(answer):
    answer = THINK_RE.sub("", answer).strip()
    answer = answer.removeprefix("<текст>").removesuffix("</текст>").strip()
    return answer


def checked(raw, answer):
    """Permit punctuation and small, similar-sounding substitutions (including cross-alphabet
    terms like гитхаб -> GitHub). Reject answers to questions, lost thoughts, invented words,
    changed facts/numbers/negations, and deleted emphatic repetitions."""
    answer = clean_answer(answer)
    base, consumed = repair(raw, answer)
    cand = _trim_consumed_tail(answer, consumed)
    a, b = words(base), words(cand)
    if not b or FACT.findall(base.lower()) != FACT.findall(cand.lower()):
        return base
    if any(base.endswith(mark) and not cand.endswith(mark) for mark in ("...", "…", "!", "?")):
        return base
    for tag, i, j, k, l in SequenceMatcher(None, a, b, autojunk=False).get_opcodes():
        if tag == "equal":
            continue
        if tag != "replace" or max(j - i, l - k) > 4:
            return base
        # Reconstruct original-case slice from cand for acronym matching (e.g. API)
        raw_slice = " ".join(a[i:j])
        cand_tokens = WORD.findall(cand)
        cand_slice = " ".join(cand_tokens[k:l]) if l <= len(cand_tokens) else " ".join(b[k:l])
        if similar(raw_slice, cand_slice) < 0.62:
            return base
    return cand


def main():
    out = os.fdopen(os.dup(1), "w", buffering=1)
    os.dup2(2, 1)  # library warnings go to stderr, never JSON stdout

    from mlx_lm import load, generate
    model, tokenizer = load("./model")
    out.write(json.dumps({"ready": True}) + "\n")

    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
            raw = req.get("text", "")
            if not raw or len(raw) > 12000:
                out.write(json.dumps({"answer": "", "text": "", "error": "too long"}) + "\n")
                continue
            prompt = tokenizer.apply_chat_template(
                [
                    {"role": "system", "content": req["instruction"]},
                    {"role": "user", "content": raw},
                ],
                tokenize=False,
                add_generation_prompt=True,
            ) + "<think>\n\n</think>\n\n"
            max_tok = min(1600, max(128, len(raw) + 128))
            answer = generate(model, tokenizer, prompt=prompt, max_tokens=max_tok, verbose=False).strip()
            out.write(json.dumps({"answer": answer, "text": checked(raw, answer)}, ensure_ascii=False) + "\n")
        except Exception as exc:
            out.write(json.dumps({"error": repr(exc)[:200]}, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main()
