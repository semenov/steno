import Foundation
@testable import Steno
import XCTest

/// Run with tools/swift-test.sh, which builds what they start.
final class StenoTests: XCTestCase {
    static let half = 16000
    nonisolated(unsafe) static var dir = "", link = "", key = ""
    nonisolated(unsafe) static var server: Process?, relay: Process?
    static let relayPort = 18291, port = 18290

    static func start(_ name: String, _ args: [String] = [], wait: Bool = false) -> (Process, String) {
        let p = Process(), out = Pipe()
        p.executableURL = URL(fileURLWithPath: "\(dir)/\(name)")
        p.arguments = args
        p.environment = ProcessInfo.processInfo.environment.merging([
            "STENO_STATE": "\(dir)/state", "STENO_PORT": "\(port)", "PORT": "\(relayPort)", "STENO_MACS": mac,
        ]) { $1 }
        if wait { p.standardOutput = out }
        try! p.run()
        guard wait else { return (p, "") }
        let text = String(decoding: out.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        p.waitUntilExit()
        return (p, text)
    }

    nonisolated(unsafe) static var mac = ""

    override class func setUp() {
        dir = ProcessInfo.processInfo.environment["STENO_TEST_DIR"] ?? ""
        guard !dir.isEmpty else { return }
        mac = start("steno", ["relay", "ws://127.0.0.1:\(relayPort)"], wait: true).1.split(separator: " ").last.map {
            $0.trimmingCharacters(in: .whitespacesAndNewlines)
        } ?? ""
        let words = start("steno", ["app", "add", "swift-test"], wait: true).1.split(whereSeparator: \.isWhitespace).map(String.init)
        key = words.first { $0.hasPrefix("steno_") } ?? ""
        link = words.first { $0.hasPrefix("steno://") } ?? ""
        relay = start("relay").0
        server = start("steno", ["serve"]).0
    }

    override class func tearDown() {
        for p in [server, relay] { p?.terminate(); p?.waitUntilExit() }
    }

    override func setUp() async throws {
        try XCTSkipIf(Self.dir.isEmpty, "run tools/swift-test.sh")
        let steno = try Steno(link: Self.link)
        for _ in 0 ..< 100 {
            if (try? await steno.check()) != nil { return }
            try await Task.sleep(for: .milliseconds(100))
        }
        XCTFail("steno isn't there")
    }

    func tone(_ bytes: Int) -> Data {
        var d = Data(capacity: bytes)
        for i in 0 ..< bytes / 2 { withUnsafeBytes(of: Int16(i % 20 < 10 ? -3000 : 3000).littleEndian) { d.append(contentsOf: $0) } }
        return d
    }

    func testStream() async throws {
        for steno in [Steno(key: Self.key, port: Self.port), try Steno(link: Self.link)] {
            let r = steno.record(terms: ["Tailscale", Term("WORD", heard: ["слово"])])
            r.send(tone(Self.half))
            var all: [Transcript] = []
            for try await t in r.updates {
                all.append(t)
                if all.count == 1 { r.finish() }
            }
            XCTAssertEqual(all.first?.text, "WORD")
            XCTAssertEqual(all.last, all.last.map { Transcript($0.text, true) })
            XCTAssertEqual(all.last?.text, "WORD 16000, Claude.")
            let kept = await r.audio
            XCTAssertEqual(kept.count, Self.half)
        }
    }

    func testFile() async throws {
        let pcm = tone(3_000_000) // more than may be on its way at once
        var wav = Data("RIFF".utf8)
        func u32(_ n: Int) -> Data { withUnsafeBytes(of: UInt32(n).littleEndian) { Data($0) } }
        wav += u32(36 + pcm.count) + Data("WAVEfmt ".utf8) + u32(16) + Data([1, 0, 1, 0]) + u32(16000) + u32(32000)
        wav += Data([2, 0, 16, 0]) + Data("data".utf8) + u32(pcm.count) + pcm
        let url = FileManager.default.temporaryDirectory.appending(path: "steno-\(UUID()).wav")
        try wav.write(to: url)
        defer { try? FileManager.default.removeItem(at: url) }
        for steno in [Steno(key: Self.key, port: Self.port), try Steno(link: Self.link)] {
            let t = try await steno.transcribe(url)
            XCTAssertTrue(t.text.hasSuffix(" 3000000, Claude."), t.text)
        }
        try Data("no audio".utf8).write(to: url)
        do {
            _ = try await Steno(link: Self.link).transcribe(url)
            XCTFail("no error")
        } catch { XCTAssertEqual(error, .failed("This isn't audio ffmpeg can read")) }
    }

    /// The relay goes away in the middle and comes back; so does steno, which forgets everything.
    func testComesBack() async throws {
        for what in ["relay", "steno"] {
            let r = try Steno(link: Self.link).record()
            r.send(tone(Self.half))
            var broke = false
            var last = Transcript("", false)
            for try await t in r.updates {
                last = t
                guard !broke else { continue }
                broke = true
                if what == "relay" {
                    Self.relay?.terminate(); Self.relay?.waitUntilExit()
                    r.send(tone(Self.half))
                    Self.relay = Self.start("relay").0
                } else {
                    Self.server?.terminate(); Self.server?.waitUntilExit()
                    r.send(tone(Self.half))
                    Self.server = Self.start("steno", ["serve"]).0
                }
                r.finish()
            }
            XCTAssertTrue(last.isFinal && last.text.hasSuffix(" 32000, Claude."), "\(what): \(last)")
        }
    }

    func testErrors() async throws {
        func fails(_ steno: Steno, _ want: StenoError, within: Double, line: UInt = #line) async {
            let t = Date()
            do {
                for try await _ in steno.record().updates {}
                XCTFail("no error", line: line)
            } catch { XCTAssertEqual(error as? StenoError, want, line: line) }
            XCTAssertLessThan(Date().timeIntervalSince(t), within, line: line)
        }
        let wrong = Self.link.split(separator: "#")[0] + "#steno_wrong"
        await fails(try Steno(link: String(wrong)), .keyRefused, within: 2)
        await fails(Steno(key: "steno_wrong", port: Self.port), .keyRefused, within: 2)
        await fails(Steno(key: Self.key, port: 18299), .macOffline, within: 2)
        await fails(try Steno(link: Self.link.replacingOccurrences(of: "\(Self.relayPort)", with: "18299")), .noConnection, within: 2)
        await fails(try Steno(link: Self.link.replacingOccurrences(of: Self.mac, with: String(repeating: "0", count: 32))), .macOffline, within: 2)
        XCTAssertThrowsError(try Steno(link: "https://example.com"))

        // The Mac falls asleep: its connection is there and nobody answers.
        kill(Self.server!.processIdentifier, SIGSTOP)
        await fails(try Steno(link: Self.link), .macOffline, within: 5.5)
        kill(Self.server!.processIdentifier, SIGCONT)
    }

    func testCancel() async throws {
        let r = try Steno(link: Self.link).record()
        r.send(tone(Self.half))
        do {
            for try await _ in r.updates { r.cancel() }
            XCTFail("no error")
        } catch { XCTAssertEqual(error as? StenoError, .cancelled) }
    }
}

private extension Transcript {
    init(_ text: String, _ isFinal: Bool) { self.init(text: text, isFinal: isFinal) }
}
