import Foundation

/// Speech recognition by steno, on the user's own Mac.
///
///     let steno = try Steno(link: "steno://...")          // from anywhere, through the relay
///     let steno = Steno(key: "steno_...")                 // an app on the same Mac
///
///     let recording = steno.record(terms: ["Tailscale"])
///     recording.send(pcm)                                 // 16 kHz mono 16-bit, as it's captured
///     for try await t in recording.updates { show(t.text) }
///
/// `steno app add <name>` on the Mac gives the link and the key. A link is a secret: keep it in the
/// keychain, not in the code.
public struct Steno: Sendable {
    let place: Place

    public init(link: String) throws(StenoError) {
        guard let place = Place(link: link) else { throw .badLink }
        self.place = place
    }

    public init(key: String, port: Int = 8190) { place = .local(port: port, key: key) }

    /// Is the Mac there, and does it know the key? Throws within some 5 seconds when not.
    public func check() async throws(StenoError) {
        let (wire, answer) = try await open(Hello(status: true))
        wire.close()
        if let e = StenoError(answer) { throw e }
    }

    /// Starts a recording: live text while audio comes in. It connects by itself.
    public func record(terms: [Term] = [], voiceGate: Bool = true) -> Recording {
        Recording(self, terms: terms, gate: voiceGate)
    }

    /// The text of a whole audio or video file.
    public func transcribe(_ file: URL, terms: [Term] = []) async throws(StenoError) -> Transcript {
        guard let handle = try? FileHandle(forReadingFrom: file) else { throw .failed("The file can't be read") }
        defer { try? handle.close() }
        let (wire, first) = try await open(Hello(terms: terms, file: true))
        defer { wire.close() }
        if let e = StenoError(first) { throw e }
        do {
            return try await withTaskCancellationHandler {
                var sent = 0, have = 0
                while let chunk = try handle.read(upToCount: Limits.chunk), !chunk.isEmpty {
                    while sent + chunk.count - have > Limits.ahead {
                        let a = try await wire.receive()
                        if let e = StenoError(a) { throw e }
                        have = a.have ?? have
                    }
                    try await wire.send(binary: chunk)
                    sent += chunk.count
                }
                try await wire.send(["end": true])
                while true {
                    let a = try await wire.receive()
                    if let e = StenoError(a) { throw e }
                    if a.final == true { return Transcript(text: a.text ?? "", isFinal: true) }
                }
            } onCancel: { wire.close() }
        } catch { throw Task.isCancelled ? .cancelled : wire.meaning(of: error) }
    }

    /// Connects, says hello and gives the first answer; all of it in `Limits.connect`.
    func open(_ hello: Hello) async throws(StenoError) -> (Wire, Answer) {
        let wire = Wire(place)
        let late = Task {
            try await Task.sleep(for: Limits.connect)
            wire.close(late: true)
        }
        defer { late.cancel() }
        do {
            let a = try await withTaskCancellationHandler {
                try await wire.shakeHands()
                var hello = hello
                hello.key = place.key
                try await wire.send(hello)
                return try await wire.receive()
            } onCancel: { wire.close() }
            return (wire, a)
        } catch {
            wire.close()
            throw Task.isCancelled ? .cancelled : wire.meaning(of: error)
        }
    }
}

public struct Transcript: Sendable, Equatable {
    /// All of it, from the start of the recording.
    public let text: String
    public let isFinal: Bool
}

/// A word the app expects. steno finds it by its sound; `heard` is for when it doesn't.
public struct Term: Sendable, Encodable, ExpressibleByStringLiteral {
    public let write: String
    public let heard: [String]

    public init(_ write: String, heard: [String] = []) {
        self.write = write
        self.heard = heard
    }

    public init(stringLiteral: String) { self.init(stringLiteral) }
}

public enum StenoError: LocalizedError, Equatable, Sendable {
    /// The Mac is asleep, off or offline, or steno isn't running there. On-device recognition could step in.
    case macOffline
    /// The relay can't be reached: most likely this device is offline.
    case noConnection
    case keyRefused
    case badLink
    case busy
    case cancelled
    case failed(String)

    public var errorDescription: String? {
        switch self {
        case .macOffline: "The Mac is offline: it's asleep, or steno isn't running."
        case .noConnection: "No connection"
        case .keyRefused: "steno doesn't know this app's key, or it was revoked."
        case .badLink: "This isn't a steno link."
        case .busy: "Too many recordings at once"
        case .cancelled: "Cancelled"
        case .failed(let why): why
        }
    }

    init?(_ a: Answer) {
        guard let error = a.error else { return nil }
        switch a.code {
        case "key": self = .keyRefused
        case "busy": self = .busy
        default: self = .failed(error)
        }
    }
}

enum Limits {
    static let connect: Duration = .seconds(5)
    /// How long a recording tries to get back to the Mac after its connection broke.
    static let comeBack: Duration = .seconds(20)
    static let chunk = 64 << 10
    /// Audio on its way that steno hasn't said it has.
    static let ahead = 1 << 20
}
