import Foundation
import Steno
import XCTest

/// The installed steno with the real model: one recording at the pace of speech, on this Mac and
/// through the relay at once, and how much later the relay's texts come.
///
///     STENO_KEY=... STENO_LINK=... STENO_WAV=<16 kHz mono, plain header> swift test --filter RealTests
final class RealTests: XCTestCase {
    func testRelayDelay() async throws {
        let env = ProcessInfo.processInfo.environment
        guard let key = env["STENO_KEY"], let link = env["STENO_LINK"], let wav = env["STENO_WAV"] else { throw XCTSkip("no link") }
        let file = URL(fileURLWithPath: wav)
        let pcm = try Data(contentsOf: file).dropFirst(44)
        let far = try Steno(link: link), near = Steno(key: key)
        for _ in 0 ..< 3 {
            let t = Date()
            try await far.check()
            print(String(format: "connecting and an answer: %.2f s", Date().timeIntervalSince(t)))
        }
        _ = try await near.transcribe(file) // loads the model
        async let a = Self.play(near, pcm)
        async let b = Self.play(far, pcm)
        let (n, f) = try await (a, b)
        XCTAssertEqual(n.last?.0, f.last?.0)
        print("text: \(f.last?.0 ?? "")")
        for t in f.dropLast() { // the final one is often the same text again
            let here = n.first { $0.0 == t.0 }.map { String(format: "%.2f", $0.1) } ?? "-"
            print("came \(here) here, " + String(format: "%.2f", t.1) + " by relay: …\(t.0.suffix(25))")
        }
        let late = f.dropLast().compactMap { t in n.first { $0.0 == t.0 }.map { t.1 - $0.1 } }.sorted()
        print(String(format: "relay later by: median %.3f s, most %.3f s, %d texts; final %.3f s after the end, here %.3f",
                     late[late.count / 2], late.last!, late.count, f.last!.1 - f.last!.2, n.last!.1 - n.last!.2))
        let t = Date()
        let whole = try await far.transcribe(file)
        print(String(format: "the file through the relay: %.2f s: %@", Date().timeIntervalSince(t), whole.text))
    }

    /// Each text, when it came, and when the audio ended.
    private static func play(_ steno: Steno, _ pcm: Data) async throws -> [(String, Double, Double)] {
        let r = steno.record(), start = Date(), step = 4800
        let sending = Task {
            for (i, at) in stride(from: pcm.startIndex, to: pcm.endIndex, by: step).enumerated() {
                try await Task.sleep(for: .seconds(max(0, start.timeIntervalSinceNow + Double(i + 1) * 0.15)))
                r.send(pcm[at ..< min(at + step, pcm.endIndex)])
            }
            r.finish()
            return Date().timeIntervalSince(start)
        }
        var out: [(String, Double)] = []
        for try await t in r.updates { out.append((t.text, Date().timeIntervalSince(start))) }
        let end = try await sending.value
        return out.map { ($0.0, $0.1, end) }
    }
}
