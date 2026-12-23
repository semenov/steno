import CryptoKit
import Foundation

/// Where steno is: on this Mac, or behind the relay.
enum Place: Sendable {
    case local(port: Int, key: String)
    case relay(url: URL, macKey: Data, key: String)

    var key: String {
        switch self {
        case .local(_, let key), .relay(_, _, let key): key
        }
    }

    /// steno://<relay>/<mac id>/<the Mac's public key>#<the app's key>
    init?(link: String) {
        guard let c = URLComponents(string: link.trimmingCharacters(in: .whitespacesAndNewlines)),
              c.scheme == "steno", let host = c.host, let key = c.fragment, !key.isEmpty else { return nil }
        let parts = c.path.split(separator: "/")
        guard parts.count == 2 else { return nil }
        var b64 = parts[1].replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
        b64 += String(repeating: "=", count: (4 - b64.count % 4) % 4)
        guard let macKey = Data(base64Encoded: b64), macKey.count == 32 else { return nil }
        var u = URLComponents()
        // Without TLS only for the tests' relay, on this very machine.
        u.scheme = host == "127.0.0.1" && c.query == "plain=1" ? "ws" : "wss"
        (u.host, u.port, u.path) = (host, c.port, "/v1/app")
        u.queryItems = [URLQueryItem(name: "id", value: String(parts[0]))]
        guard let url = u.url else { return nil }
        self = .relay(url: url, macKey: macKey, key: key)
    }
}

struct Hello: Encodable, Sendable {
    var key: String?
    var status: Bool?
    var terms: [Term]?
    var file: Bool?
    var gate: Bool?
    var session: String?
}

struct Answer: Decodable, Sendable {
    var session: String?
    var have: Int?
    var text: String?
    var final: Bool?
    var error: String?
    var code: String?
}

/// One connection to steno (docs/protocol.md); through the relay, encrypted end to end (tunnel.go).
/// One task sends and one receives at a time.
final class Wire: @unchecked Sendable {
    private static let urls: URLSession = {
        let c = URLSessionConfiguration.ephemeral
        c.waitsForConnectivity = false
        return URLSession(configuration: c)
    }()

    private let place: Place
    private let task: URLSessionWebSocketTask
    private var toMac: Sealer?, toApp: Sealer?
    private let lock = NSLock()
    private var isLate = false // under the lock

    init(_ place: Place) {
        self.place = place
        switch place {
        case .local(let port, let key):
            var r = URLRequest(url: URL(string: "ws://127.0.0.1:\(port)/v1/stream")!)
            r.setValue("Bearer \(key)", forHTTPHeaderField: "Authorization")
            task = Self.urls.webSocketTask(with: r)
        case .relay(let url, _, _):
            task = Self.urls.webSocketTask(with: url)
        }
        task.maximumMessageSize = 4 << 20
        task.resume()
    }

    func shakeHands() async throws {
        guard case .relay(_, let macKey, _) = place else { return }
        struct Eph: Codable { let eph: Data }
        let mine = Curve25519.KeyAgreement.PrivateKey()
        let eph = mine.publicKey.rawRepresentation
        try await task.send(.data(JSONEncoder().encode(Eph(eph: eph))))
        let theirs = try await JSONDecoder().decode(Eph.self, from: raw()).eph
        let fixed = try mine.sharedSecretFromKeyAgreement(with: .init(rawRepresentation: macKey))
        let oneTime = try mine.sharedSecretFromKeyAgreement(with: .init(rawRepresentation: theirs))
        let secret = SymmetricKey(data: fixed.withUnsafeBytes { Data($0) } + oneTime.withUnsafeBytes { Data($0) })
        let salt = Data(SHA256.hash(data: Data("steno-tunnel-v1".utf8) + macKey + eph + theirs))
        func key(_ info: String) -> Sealer {
            Sealer(key: HKDF<SHA256>.deriveKey(inputKeyMaterial: secret, salt: salt, info: Data(info.utf8), outputByteCount: 32))
        }
        (toMac, toApp) = (key("app to mac"), key("mac to app"))
    }

    func send(_ message: some Encodable) async throws {
        let json = try JSONEncoder().encode(message)
        if toMac != nil { return try await task.send(.data(toMac!.seal(Data([0]) + json))) }
        try await task.send(.string(String(decoding: json, as: UTF8.self)))
    }

    func send(binary: Data) async throws {
        try await task.send(.data(toMac != nil ? toMac!.seal(Data([1]) + binary) : binary))
    }

    func receive() async throws -> Answer {
        var d = try await raw()
        if toApp != nil { d = try toApp!.open(d).dropFirst() }
        return try JSONDecoder().decode(Answer.self, from: d)
    }

    private func raw() async throws -> Data {
        switch try await task.receive() {
        case .data(let d): d
        case .string(let s): Data(s.utf8)
        @unknown default: throw URLError(.cannotParseResponse)
        }
    }

    /// Notices a dead connection (a phone that went from Wi-Fi to 5G) in some 10 seconds.
    func keepAlive() {
        Task { [weak self] in
            while true {
                try? await Task.sleep(for: .seconds(5))
                guard let self, task.state == .running, task.closeCode == .invalid else { return }
                let answered = Flag()
                task.sendPing { if $0 == nil { answered.set() } }
                try? await Task.sleep(for: .seconds(5))
                if !answered.isSet { return close() }
            }
        }
    }

    func close(late: Bool = false) {
        if late { lock.withLock { isLate = true } }
        task.cancel(with: .normalClosure, reason: nil)
    }

    /// What a failed connection means to the app.
    func meaning(of error: Error) -> StenoError {
        if let e = error as? StenoError { return e }
        switch task.closeCode.rawValue {
        case 4404: return .macOffline
        case 4429: return .busy
        default: break
        }
        if case .local = place {
            if (task.response as? HTTPURLResponse)?.statusCode == 401 { return .keyRefused }
            return .macOffline // on the same Mac: steno isn't running
        }
        if error is CryptoKitError || error is DecodingError { return .failed("This isn't the Mac of this link.") }
        // The relay answered and the Mac didn't.
        if lock.withLock({ isLate }), task.response != nil { return .macOffline }
        return .noConnection
    }
}

private final class Flag: @unchecked Sendable {
    private let lock = NSLock()
    private var on = false
    func set() { lock.withLock { on = true } }
    var isSet: Bool { lock.withLock { on } }
}

/// ChaCha20-Poly1305 with a counter for the nonce, which isn't sent.
struct Sealer {
    let key: SymmetricKey
    private var n: UInt64 = 0

    init(key: SymmetricKey) { self.key = key }

    private mutating func nonce() throws -> ChaChaPoly.Nonce {
        defer { n += 1 }
        return try .init(data: Data(count: 4) + withUnsafeBytes(of: n.bigEndian) { Data($0) })
    }

    mutating func seal(_ plain: Data) throws -> Data {
        let box = try ChaChaPoly.seal(plain, using: key, nonce: nonce())
        return box.ciphertext + box.tag
    }

    mutating func open(_ sealed: Data) throws -> Data {
        guard sealed.count > 16 else { throw CryptoKitError.incorrectParameterSize }
        return try ChaChaPoly.open(.init(nonce: nonce(), ciphertext: sealed.dropLast(16), tag: sealed.suffix(16)), using: key)
    }
}
