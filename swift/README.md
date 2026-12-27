# The Swift package

iOS 17, macOS 14, no dependencies. Add the repo's folder as a local package (`Package.swift` is at its
root), product `Steno`.

```swift
let steno = try Steno(link: link)      // `steno app add <name>` prints it; keep it in the keychain
let recording = steno.record()
recording.send(pcm)                    // 16 kHz mono 16-bit, 0.15 s or less at a time, any thread
recording.finish()
do {
    for try await t in recording.updates { show(t.text) }     // the last one isFinal
} catch StenoError.macOffline {
    recognizeHere(await recording.audio)                      // within 5 s of starting
}
let text = try await steno.transcribe(fileURL).text
```

The service ignores legacy `terms` arguments and returns GigaAM’s own text.

An app on the same Mac uses `Steno(key:)`, past the relay; a sandboxed one needs the entitlement
`com.apple.security.network.client`. A connection lost in the middle is tried again for 20 s. The
microphone, and turning its sound into 16 kHz, is the app's. Tests: `tools/swift-test.sh`.
