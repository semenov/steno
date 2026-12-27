import Foundation

// MARK: - VoiceGate (1:1 port of steno's gate.go)

final class VoiceGate {
    static let sampleRate = 16000
    static let bytesPerSec = 32000
    static let gateFrame = 3200          // 0.1 s
    static let gateClick = 2 * 3200      // 0.2 s
    static let defaultLevel = -50.0      // dB
    static let gateLead = 3 * 3200       // 0.3 s
    static let gateTail = 8              // 0.8 s
    static let gateHush = 10             // 1.0 s pure silence

    private let level: Double
    private var buf = Data()
    private var at = 0
    private var sent = 0
    private var quiet = gateTail
    private var opened = false

    init(level: Double = VoiceGate.defaultLevel) {
        self.level = level
    }

    func reset() {
        buf.removeAll(keepingCapacity: true)
        at = 0
        sent = 0
        quiet = Self.gateTail
        opened = false
    }

    func feed(_ chunk: Data, last: Bool = false) -> Data {
        if !chunk.isEmpty {
            buf.append(chunk)
        }
        var out = Data()
        while at < buf.count {
            var end = at + Self.gateFrame
            if end > buf.count {
                if !last { break }
                end = buf.count
            }
            if at >= Self.gateClick && Self.loudness(buf, from: at, to: end) >= level {
                opened = true
                quiet = 0
                let from = max(sent, at - Self.gateLead)
                out.append(buf.subdata(in: from..<end))
                sent = end
            } else {
                quiet += 1
                if quiet <= Self.gateTail && opened {
                    out.append(buf.subdata(in: sent..<end))
                    sent = end
                } else if opened && !last && quiet <= Self.gateTail + Self.gateHush {
                    out.append(Data(count: Self.gateFrame))
                }
            }
            at = end
        }
        if last && !opened {
            out.append(buf)
        }
        return out
    }

    static func loudness(_ data: Data, from: Int = 0, to: Int? = nil) -> Double {
        let end = to ?? data.count
        let n = (end - from) / 2
        guard n > 0 else { return -120.0 }
        var sum = 0.0
        data.withUnsafeBytes { raw in
            let base = raw.baseAddress!.advanced(by: from).assumingMemoryBound(to: Int16.self)
            for i in 0..<n {
                let v = Double(Int16(littleEndian: base[i])) / 32768.0
                sum += v * v
            }
        }
        return 10.0 * log10(sum / Double(n) + 1e-12)
    }
}

// MARK: - Terms & Sounds (legacy substitutions for optional comparisons)

struct StenoTerm: Codable, Equatable {
    let write: String
    var heard: [String] = []
}

private struct TermRegexReplacement {
    let regex: NSRegularExpression
    let replacement: String

    init(pattern: String, to: String) {
        let full = "(?i)(^|[^\\p{L}\\p{N}])" + pattern + "($|[^\\p{L}\\p{N}])"
        self.regex = try! NSRegularExpression(pattern: full, options: [])
        let escaped = to
            .replacingOccurrences(of: "\\", with: "\\\\")
            .replacingOccurrences(of: "$", with: "\\$")
        self.replacement = "$1" + escaped + "$2"
    }

    func fix(_ input: String) -> String {
        var s = input
        for _ in 0..<2 {
            let range = NSRange(s.startIndex..<s.endIndex, in: s)
            s = regex.stringByReplacingMatches(in: s, options: [], range: range, withTemplate: replacement)
        }
        return s
    }
}

private enum SoundMatcher {
    static let soundSlack = 0.13
    static let endingCost = 0.3
    static let soundVowels: Set<Character> = Set("аоуиэ")

    static let letterNames: [Character: String] = [
        "a": "эи", "b": "би", "c": "си", "d": "ди", "e": "и", "f": "эф", "g": "джи",
        "h": "эич", "i": "аи", "j": "джэи", "k": "кэи", "l": "эл", "m": "эм", "n": "эн",
        "o": "оу", "p": "пи", "q": "киу", "r": "ар", "s": "эс", "t": "ти", "u": "иу",
        "v": "ви", "w": "даблиу", "x": "экс", "y": "уаи", "z": "зэт"
    ]

    static let englishGroups: [(String, String)] = [
        ("tion", "шэн"), ("igh", "аи"), ("tch", "ч"), ("sch", "ск"), ("sh", "ш"), ("ch", "ч"),
        ("ph", "ф"), ("th", "т"), ("ck", "к"), ("qu", "кв"), ("wh", "в"), ("ee", "и"),
        ("ea", "и"), ("oo", "у"), ("ou", "ау"), ("ow", "оу"), ("au", "о"), ("aw", "о"),
        ("ai", "эи"), ("ay", "эи"), ("ei", "эи"), ("ey", "и"), ("oa", "оу"), ("oi", "ои"),
        ("oy", "ои"), ("ew", "иу")
    ]

    static let soundOf: [Character: String] = [
        "a": "а", "b": "б", "c": "к", "d": "д", "e": "э", "f": "ф", "g": "г", "h": "х",
        "i": "и", "j": "дж", "k": "к", "l": "л", "m": "м", "n": "н", "o": "о", "p": "п",
        "q": "к", "r": "р", "s": "с", "t": "т", "u": "у", "v": "в", "w": "в", "x": "кс",
        "y": "и", "z": "з"
    ]

    static let nearSounds: [String: Double] = {
        var m: [String: Double] = [:]
        let pairs: [(String, Double)] = [
            ("бп", 0.3), ("дт", 0.3), ("гк", 0.4), ("зс", 0.2), ("жш", 0.3), ("вф", 0.2),
            ("ву", 0.4), ("ао", 0.3), ("эи", 0.4), ("эа", 0.3), ("оу", 0.4), ("аи", 0.6),
            ("ау", 0.5), ("эо", 0.5), ("уи", 0.6), ("ои", 0.6), ("уэ", 0.6), ("чш", 0.5),
            ("цс", 0.3), ("кх", 0.6)
        ]
        for (p, c) in pairs {
            let ch = Array(p)
            m["\(ch[0])\(ch[1])"] = c
            m["\(ch[1])\(ch[0])"] = c
        }
        return m
    }()

    static let russianEndings = ["ами", "ом", "ов", "ам", "ах", "ем", "ой", "а", "у", "е", "ы", "и", "ю", "я"]
    static let besides: Set<String> = Set("и в во с со к о об у а на не но по за из от до же бы то ну да я ты он мы вы".split(separator: " ").map(String.init))

    static func isLatin(_ c: Character) -> Bool {
        (c >= "a" && c <= "z") || (c >= "A" && c <= "Z")
    }

    static func isLetterOrDigit(_ c: Character) -> Bool {
        c.isLetter || c.isNumber
    }

    static func plainLetters(_ s: String) -> String {
        String(s.filter { isLetterOrDigit($0) }).lowercased()
    }

    static func cyrSounds(_ s: String) -> String {
        var out = ""
        for c in s.lowercased() {
            switch c {
            case "ё": out.append("о")
            case "е": out.append("э")
            case "ы", "й": out.append("и")
            case "ю": out.append("иу")
            case "я": out.append("иа")
            case "ь", "ъ": break
            case "щ": out.append("ш")
            default: out.append(c)
            }
        }
        return out
    }

    static func squeeze(_ s: String) -> [Character] {
        var out: [Character] = []
        for c in s where out.last != c {
            out.append(c)
        }
        return out
    }

    static func termParts(_ s: String) -> [String] {
        let r = Array(s)
        var out: [String] = []
        var from = -1
        func cut(_ to: Int) {
            if from >= 0 { out.append(String(r[from..<to])) }
            from = -1
        }
        for i in 0..<r.count {
            let c = r[i]
            if !isLetterOrDigit(c) {
                cut(i)
                continue
            }
            if from >= 0 && ((c.isNumber != r[i - 1].isNumber) || (c.isUppercase && r[i - 1].isLowercase)) {
                cut(i)
            }
            if from < 0 { from = i }
        }
        cut(r.count)
        return out
    }

    static func latinSounds(_ word: String, english: Bool) -> String {
        let w = Array(word.lowercased())
        let vowels: Set<Character> = Set("aeiouy")
        func isVowel(_ idx: Int) -> Bool { idx >= 0 && idx < w.count && vowels.contains(w[idx]) }
        var b = ""
        var i = 0
        outer: while i < w.count {
            let c = w[i]
            let rem = String(w[i...])
            if i == 0 && (rem.hasPrefix("kn") || rem.hasPrefix("wr")) {
                i += 1
                continue
            }
            if i > 0 && i == w.count - 1 && c == "e" && !isVowel(i - 1) {
                break
            }
            if english || rem.hasPrefix("sh") || rem.hasPrefix("ch") || rem.hasPrefix("ph") || rem.hasPrefix("ck") {
                for (g, rep) in englishGroups where rem.hasPrefix(g) {
                    b.append(rep)
                    i += g.count
                    continue outer
                }
            }
            func after(_ set: String) -> Bool { i + 1 < w.count && set.contains(w[i + 1]) }
            let open = english && (i + 3 == w.count) && w[i + 2] == "e" && !isVowel(i + 1)
            if c == "c" && after("eiy") {
                b.append("с")
            } else if english && c == "g" && after("ey") {
                b.append("дж")
            } else if open && c == "a" {
                b.append("эи")
            } else if open && c == "i" {
                b.append("аи")
            } else if open && c == "o" {
                b.append("оу")
            } else if open && c == "u" {
                b.append("иу")
            } else if english && c == "u" {
                b.append("а")
            } else if let s = soundOf[c] {
                b.append(s)
            } else {
                b.append(c)
            }
            i += 1
        }
        return b
    }

    static func soundDistance(_ a: [Character], _ b: [Character], most: Double) -> Double {
        @inline(__always) func drop(_ r: Character) -> Double {
            soundVowels.contains(r) ? 0.5 : 1.0
        }
        var row = [Double](repeating: 0, count: b.count + 1)
        for j in 0..<b.count {
            row[j + 1] = row[j] + drop(b[j])
        }
        for x in a {
            var was = row[0]
            row[0] += drop(x)
            var least = row[0]
            for j in 0..<b.count {
                let y = b[j]
                let c: Double = (x == y) ? 0.0 : (nearSounds["\(x)\(y)"] ?? 1.2)
                let next = min(was + c, min(row[j + 1] + drop(x), row[j] + drop(y)))
                was = row[j + 1]
                row[j + 1] = next
                if next < least { least = next }
            }
            if least > most { return least }
        }
        return row[b.count]
    }
}

struct SoundTerm {
    let write: String
    let plain: String
    var sounds: [[Character]] = []
    var exact: [[Character]] = []
    var words: Int

    init?(write: String) {
        self.write = write
        self.plain = SoundMatcher.plainLetters(write)
        let parts = SoundMatcher.termParts(write)
        guard !parts.isEmpty else { return nil }
        self.words = parts.count
        var latin = false
        var english = ""
        var letters = ""
        for p in parts {
            let low = Array(p.lowercased())
            guard let first = low.first else { continue }
            if !SoundMatcher.isLatin(first) {
                let cs = SoundMatcher.cyrSounds(String(low))
                english += cs
                letters += cs
                continue
            }
            latin = true
            if low.count <= 5 && p == p.uppercased() {
                var spelled = ""
                for r in low {
                    spelled += SoundMatcher.letterNames[r] ?? ""
                }
                if parts.count == 1 {
                    self.words = low.count
                    if low.count >= 3 {
                        self.exact.append(Array(SoundMatcher.latinSounds(p, english: false)))
                    }
                }
                english += spelled
                letters += spelled
                continue
            }
            english += SoundMatcher.latinSounds(p, english: true)
            letters += SoundMatcher.latinSounds(p, english: false)
        }
        if !latin {
            if Array(plain).count < 3 { return nil }
            return
        }
        for s in [SoundMatcher.squeeze(english), SoundMatcher.squeeze(letters)] {
            if s.count >= 5 {
                self.sounds.append(s)
            } else if s.count >= 4 {
                self.exact.append(s)
            }
        }
        if plain.count < 2 { return nil }
    }

    fileprivate func match(_ h: HeardWords) -> Double {
        if h.plain == plain { return 0 }
        if h.latin || h.n > words + 1 { return -1 }
        var best = -1.0
        for (i, heard) in h.ends.enumerated() {
            if i == 0 && exact.contains(where: { $0 == heard }) {
                return 0
            }
            let cut = (i > 0) ? SoundMatcher.endingCost : 0.0
            for x in sounds {
                let most = SoundMatcher.soundSlack * Double(x.count) - cut
                if abs(Double(x.count - heard.count)) * 0.5 > most { continue }
                if x.count < 8,
                   let xf = x.first, let hf = heard.first,
                   SoundMatcher.soundVowels.contains(xf) != SoundMatcher.soundVowels.contains(hf) {
                    continue
                }
                let d = SoundMatcher.soundDistance(x, heard, most: most)
                if d <= most && (best < 0 || d + cut < best) {
                    best = d + cut
                }
            }
        }
        return best
    }
}

private struct TextWord {
    let from: String.Index
    let to: String.Index
    let plain: String
    let latin: Bool
    let sounds: [String]
}

private struct HeardWords {
    let n: Int
    let plain: String
    let latin: Bool
    let ends: [[Character]]
}

final class TermSet {
    private static let baseTerms: [TermRegexReplacement] = {
        let end = "(?:а|у|е|ом|ы|и|ов)?"
        let list: [(String, String)] = [
            ("(?:оп[еэ]н|оп)[ -]?(?:а+[ийя]+|эй[ -]?ай)", "OpenAI"),
            ("(?:лайф|лайв)[ -]тран[сз]крайб", "Live Transcribe"),
            ("тран[сз]крайб", "Transcribe"),
            ("р[иеэ]+[ая]?л[ -]?тайм" + end, "real-time"),
            ("(?:транслейт|танслейт)" + end, "Translate"),
            ("(?:ворк|уорк)[ -]?фло[уу]?", "workflow"),
            ("клод[ -]код" + end, "Claude Code"),
            ("клод" + end, "Claude"),
            ("виспер" + end, "Whisper"),
            ("(?:гит|гид)[ -]?хаб" + end, "GitHub"),
            ("(?:икс|экс)[ -]?код" + end, "Xcode"),
            ("свифт[ -]?(?:ю[ -]?ай|юи)", "SwiftUI"),
            ("мейк инстал+", "make install"),
            ("мд", "MD")
        ]
        return list.map { TermRegexReplacement(pattern: $0.0, to: $0.1) }
    }()

    static let defaultAppTerms: [StenoTerm] = [
        StenoTerm(write: "Hegemon", heard: ["гегемон", "хегемон"]),
        StenoTerm(write: "steno", heard: ["стено", "стена", "стен о"]),
        StenoTerm(write: "GigaAM", heard: ["гига ам", "гигаам", "гига эм"]),
        StenoTerm(write: "Core ML", heard: ["кор мл", "кор эм эл"]),
        StenoTerm(write: "Tailscale"),
        StenoTerm(write: "homebase"),
        StenoTerm(write: "Relay"),
        StenoTerm(write: "DeepSeek"),
        StenoTerm(write: "API"),
        StenoTerm(write: "VPN"),
        StenoTerm(write: "Docker"),
        StenoTerm(write: "Kubernetes"),
        StenoTerm(write: "Postgres"),
        StenoTerm(write: "Cloudflare"),
        StenoTerm(write: "GitHub Actions"),
    ]

    private var heard: [TermRegexReplacement] = []
    private var sounds: [SoundTerm] = []

    init(terms: [StenoTerm] = []) {
        for w in terms.prefix(200) {
            let to = w.write.split(whereSeparator: \.isWhitespace).joined(separator: " ")
            if to.isEmpty || to.utf8.count > 80 { continue }
            for rawH in w.heard {
                let h = rawH.split(whereSeparator: \.isWhitespace).joined(separator: " ")
                if !h.isEmpty && h.utf8.count <= 200 {
                    let pat = NSRegularExpression.escapedPattern(for: h).replacingOccurrences(of: " ", with: "[ -]")
                    heard.append(TermRegexReplacement(pattern: pat, to: to))
                }
            }
            if let st = SoundTerm(write: to) {
                sounds.append(st)
            }
        }
    }

    func fix(_ input: String) -> String {
        var s = input
        for r in heard {
            s = r.fix(s)
        }
        if !sounds.isEmpty {
            s = Self.fixSounds(s, terms: sounds)
        }
        for r in Self.baseTerms {
            s = r.fix(s)
        }
        return s
    }

    private static func textWords(_ s: String) -> [TextWord] {
        var out: [TextWord] = []
        var from: String.Index?
        func cut(_ to: String.Index) {
            guard let f = from else { return }
            let sub = String(s[f..<to])
            let plain = sub.lowercased()
            let lat = plain.first.map(SoundMatcher.isLatin) ?? false
            var snds: [String] = []
            if !lat {
                snds.append(SoundMatcher.cyrSounds(plain))
                for e in SoundMatcher.russianEndings where plain.hasSuffix(e) {
                    let stem = String(plain.dropLast(e.count))
                    if stem.utf8.count >= 8 {
                        snds.append(SoundMatcher.cyrSounds(stem))
                    }
                }
            }
            out.append(TextWord(from: f, to: to, plain: plain, latin: lat, sounds: snds))
            from = nil
        }
        var idx = s.startIndex
        while idx < s.endIndex {
            let c = s[idx]
            if SoundMatcher.isLetterOrDigit(c) {
                if from == nil { from = idx }
            } else {
                cut(idx)
            }
            idx = s.index(after: idx)
        }
        cut(s.endIndex)
        return out
    }

    private static func joinWords(_ words: ArraySlice<TextWord>) -> HeardWords {
        var plain = ""
        var latin = true
        var stem = ""
        var ends: [[Character]] = []
        let arr = Array(words)
        for (i, w) in arr.enumerated() {
            plain += w.plain
            latin = latin && w.latin
            let snds = w.latin ? [SoundMatcher.latinSounds(w.plain, english: true)] : w.sounds
            if i < arr.count - 1 {
                stem += snds.first ?? ""
                continue
            }
            for e in snds {
                let sq = SoundMatcher.squeeze(stem + e)
                if !sq.isEmpty {
                    ends.append(sq)
                }
            }
        }
        return HeardWords(n: arr.count, plain: plain, latin: latin, ends: ends)
    }

    private static func fixSounds(_ s: String, terms: [SoundTerm]) -> String {
        guard !terms.isEmpty else { return s }
        let longest = terms.map { $0.words + 1 }.max() ?? 1
        let words = textWords(s)
        var out = ""
        var at = s.startIndex
        var i = 0
        while i < words.count {
            var chosen: SoundTerm?
            var chosenN = 0
            var best = 0.0
            var j = i + 1
            while j <= words.count && (j - i) <= longest {
                if j > i + 1 {
                    let gap = String(s[words[j - 2].to..<words[j - 1].from])
                    if (gap != " " && gap != "-") || SoundMatcher.besides.contains(words[i].plain) {
                        break
                    }
                    if SoundMatcher.besides.contains(words[j - 1].plain) {
                        j += 1
                        continue
                    }
                }
                let h = joinWords(words[i..<j])
                for t in terms {
                    let d = t.match(h)
                    if d >= 0 && (chosen == nil || d < best || (d == best && (j - i) > chosenN)) {
                        chosen = t
                        chosenN = j - i
                        best = d
                    }
                }
                j += 1
            }
            guard let by = chosen else {
                i += 1
                continue
            }
            out.append(contentsOf: s[at..<words[i].from])
            out.append(by.write)
            at = words[i + chosenN - 1].to
            i += chosenN
        }
        out.append(contentsOf: s[at..<s.endIndex])
        return out
    }
}

final class TermFixer {
    private let terms: TermSet
    private var ready = ""
    private var tail = ""

    init(terms: TermSet = TermSet()) {
        self.terms = terms
    }

    func reset() {
        ready = ""
        tail = ""
    }

    func add(_ delta: String) {
        guard !delta.isEmpty else { return }
        tail += delta
        guard tail.count >= 1000 else { return }
        let limitIdx = tail.index(tail.endIndex, offsetBy: -300)
        var cut: String.Index?
        var idx = tail.startIndex
        var prev: Character?
        while idx < limitIdx {
            let c = tail[idx]
            if c.isWhitespace, let p = prev, ".!?".contains(p) {
                cut = idx
            }
            prev = c
            idx = tail.index(after: idx)
        }
        if let cutIdx = cut {
            ready += terms.fix(String(tail[..<cutIdx]))
            tail = String(tail[cutIdx...])
        }
    }

    var text: String {
        (ready + terms.fix(tail)).trimmingCharacters(in: .whitespacesAndNewlines)
    }
}
