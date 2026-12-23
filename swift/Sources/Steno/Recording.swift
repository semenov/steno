import Foundation

/// One live recording. It keeps its audio until the end: after a lost connection it goes on by
/// itself, and if the Mac is gone for good the app can still give `audio` to another recognizer.
public final class Recording: Sendable {
    /// The text as it grows; the last one `isFinal`. Throws a `StenoError`. For one reader.
    public let updates: AsyncThrowingStream<Transcript, Error>
    private let input: AsyncStream<Core.Input>.Continuation
    private let core: Core

    init(_ steno: Steno, terms: [Term], gate: Bool) {
        let (updates, out) = AsyncThrowingStream.makeStream(of: Transcript.self)
        let (inputs, input) = AsyncStream.makeStream(of: Core.Input.self)
        let core = Core(steno, Hello(terms: terms, gate: gate), out)
        self.updates = updates
        self.input = input
        self.core = core
        let run = Task { await core.run() }
        Task {
            for await i in inputs { await core.take(i) }
        }
        out.onTermination = { why in
            if case .cancelled = why { input.yield(.cancel) }
            input.finish()
            if case .cancelled = why { Task { try? await Task.sleep(for: .seconds(1)); run.cancel() } }
        }
    }

    /// Audio: 16 kHz, mono, 16-bit little-endian PCM. Returns at once, from any thread. A word waits
    /// for its piece, so send 0.15 s or less at a time.
    public func send(_ pcm: Data) { input.yield(.audio(pcm)) }

    /// No more audio; the final text comes in `updates`, about 0.1 s later.
    public func finish() { input.yield(.end) }

    /// The recording isn't wanted any more. `updates` throws `cancelled`.
    public func cancel() { input.yield(.cancel) }

    /// Everything recorded so far.
    public var audio: Data { get async { await core.audio } }
}

actor Core {
    enum Input { case audio(Data), end, cancel }

    private(set) var audio = Data()
    private let steno: Steno
    private let hello: Hello
    private let out: AsyncThrowingStream<Transcript, Error>.Continuation
    private var ended = false, cancelled = false
    // Of the present connection:
    private var wire: Wire?
    private var session: String?
    private var sent = 0, have = 0
    private var saidEnd = false, sending = false

    init(_ steno: Steno, _ hello: Hello, _ out: AsyncThrowingStream<Transcript, Error>.Continuation) {
        (self.steno, self.hello, self.out) = (steno, hello, out)
    }

    func take(_ i: Input) async {
        switch i {
        case .audio(let d): if !ended { audio.append(d) }
        case .end: ended = true
        case .cancel:
            guard !cancelled else { return }
            cancelled = true
            out.finish(throwing: StenoError.cancelled)
            // A send that's under way goes first: `push` says it then.
            if !sending, let wire {
                sending = true
                try? await wire.send(["drop": true])
                wire.close()
            }
            return
        }
        await push()
    }

    /// Sends what there is to send. One at a time: the order of messages matters.
    private func push() async {
        guard !sending, let w = wire else { return }
        sending = true
        defer { if wire === w { sending = false } }
        while wire === w {
            do {
                if cancelled {
                    try await w.send(["drop": true])
                    return w.close()
                }
                let n = min(Limits.chunk, audio.count - sent, have + Limits.ahead - sent)
                if n > 0 {
                    let from = sent
                    sent += n
                    try await w.send(binary: audio.subdata(in: from..<from + n))
                } else if ended, sent == audio.count, !saidEnd {
                    saidEnd = true
                    try await w.send(["end": true])
                } else {
                    return
                }
            } catch {
                return w.close() // `run` is reading from it and hears of it
            }
        }
    }

    func run() async {
        var lost: ContinuousClock.Instant? // since when there's no connection
        var pause = Duration.milliseconds(200)
        while !cancelled {
            do {
                try await connect()
                lost = nil
                pause = .milliseconds(200)
                if try await listen() { return out.finish() }
            } catch {
                wire?.close()
                let why = wire?.meaning(of: error) ?? (error as? StenoError) ?? .noConnection
                let connected = wire != nil
                wire = nil
                sending = false
                if cancelled { return }
                if connected { lost = .now }
                // Never there at all: the app should know at once. Otherwise it's worth waiting.
                guard why == .macOffline || why == .noConnection, let since = lost,
                      since.duration(to: .now) < Limits.comeBack
                else { return out.finish(throwing: why) }
                try? await Task.sleep(for: pause)
                pause = min(pause * 2, .seconds(2))
            }
        }
    }

    private func connect() async throws {
        var h = hello
        h.session = session
        var (w, a) = try await steno.open(h)
        if a.code == "gone" { // steno was restarted: all of the audio goes again
            w.close()
            h.session = nil
            (w, a) = try await steno.open(h)
        }
        if let e = StenoError(a) {
            w.close()
            throw e
        }
        (session, have, sent, saidEnd, sending) = (a.session, a.have ?? 0, a.have ?? 0, false, false)
        wire = w
        w.keepAlive()
        Task { await push() }
    }

    /// Reads until the final text.
    private func listen() async throws -> Bool {
        while let w = wire {
            let a = try await w.receive()
            if a.code == "dropped" { throw URLError(.networkConnectionLost) } // steno is restarting
            if let e = StenoError(a) { throw e }
            if let n = a.have {
                have = n
                Task { await push() }
            }
            if let t = a.text {
                out.yield(Transcript(text: t, isFinal: a.final == true))
                if a.final == true {
                    w.close()
                    return true
                }
            }
        }
        return false
    }
}
