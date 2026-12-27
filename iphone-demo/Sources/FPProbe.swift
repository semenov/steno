import UIKit

// Monotonic clock starting at the app entry point, before SwiftUI presents a window.
enum LabClock {
    static var start = now
    static var now: Double { ProcessInfo.processInfo.systemUptime }
}

final class FPProbe {
    let first: GigaComputeMode
    let long = CommandLine.arguments.contains("-tenMinutes")
    let url = URL.documentsDirectory.appendingPathComponent("fp-probe.jsonl")
    init(first: GigaComputeMode) { self.first = first }

    func log(_ event: String, _ fields: [String: Any] = [:]) throws {
        let v = SystemMetrics.memoryInfo()
        var row: [String: Any] = [
            "event": event, "t": LabClock.now - LabClock.start,
            "foot": v.phys_footprint.mib, "peak": v.ledger_phys_footprint_peak.mib,
            "rss": v.resident_size.mib, "external": v.external.mib, "internal": v.internal.mib,
            "neural": v.ledger_tag_neural_footprint.mib, "otherNeural": v.ledger_tag_neural_nofootprint.mib,
            "compressed": v.compressed.mib, "pid": ProcessInfo.processInfo.processIdentifier
        ]
        row.merge(fields) { _, b in b }
        var data = try JSONSerialization.data(withJSONObject: row)
        data.append(10)
        let file = try FileHandle(forWritingTo: url)
        defer { try? file.close() }
        try file.seekToEnd()
        try file.write(contentsOf: data)
    }

    @MainActor func sample(_ elapsed: Double, _ index: Int) throws {
        let dev = UIDevice.current
        try log("sample", ["elapsed": elapsed, "index": index, "battery": dev.batteryLevel,
                           "power": SystemMetrics.batteryStateName(dev.batteryState),
                           "thermal": SystemMetrics.thermalName(ProcessInfo.processInfo.thermalState),
                           "active": UIApplication.shared.applicationState == .active])
    }

    typealias Status = @MainActor @Sendable (String) -> Void

    func run(_ status: @escaping Status) async throws {
        try Data().write(to: url, options: .atomic)
        try log("start", ["first": first.rawValue, "long": long])
        await status("Читаю словарь и данные модели")
        let aux = try GigaAuxWeights()
        try log("aux")
        let second: GigaComputeMode = first == .gpu ? .ane : .gpu
        for (i, mode) in (long ? [first, second] : [first, second, first]).enumerated() {
            let title = mode == .gpu ? "GPU + CPU" : "Авто"
            await status("\(title) · загружаю и подготавливаю модель")
            try log("before", ["mode": mode.rawValue])
            let begin = LabClock.now
            var engine: GigaAMEngine? = try autoreleasepool {
                try GigaAMEngine(aux: aux, variant: .fp16, computeMode: mode) { load in
                    try? self.log("loaded", ["load": load])
                    DispatchQueue.main.async { status(String(format: "%@ · подготовка %.2f с · прогреваю", title, load)) }
                }
            }
            let ready = LabClock.now
            let warm = engine!.warmupSeconds
            let load = engine!.loadSeconds
            try log("ready", ["duration": ready - begin, "load": load, "warm": warm, "sinceStart": ready - LabClock.start])
            let summary = String(format: "%@ · подготовка %.2f с · прогрев %.2f с · всего %.2f с", title, load, warm, ready - (i == 0 ? LabClock.start : begin))
            await status(summary)
            try await stream(engine!, index: i, summary: summary, status: status)
            await status("\(title) · освобождаю модель")
            engine = nil
            try log("released")
            try await Task.sleep(for: .seconds(1))
            try log("settled")
        }
        try log("done")
    }

    private func stream(_ engine: GigaAMEngine, index: Int, summary: String, status: Status) async throws {
        let dir = Bundle.main.bundleURL.appendingPathComponent("BenchAudio")
        let clips = try (0..<4).map { n in
            Data(try Data(contentsOf: dir.appendingPathComponent("words\(n).wav")).dropFirst(44))
        }
        var sent = 0, next = 0, round = 0
        let total = long ? 600 * 32000 : clips.reduce(0) { $0 + $1.count }
        let start = LabClock.now
        try await sample(0, index)
        var maxLag = 0.0
        while sent < total {
            let pcm = clips[round % clips.count]
            try engine.reset()
            let gate = VoiceGate()
            var offset = 0
            var events: [[String: Any]] = []
            let origin = Double(sent) / 32000
            while offset < pcm.count && sent < total {
                let size = min(4800, pcm.count - offset, total - sent)
                sent += size
                let due = start + Double(sent) / 32000
                if long && due > LabClock.now { try await Task.sleep(for: .seconds(max(0, due - LabClock.now))) }
                let delta = try autoreleasepool {
                    try engine.feedPCM(gate.feed(pcm.subdata(in: offset..<(offset+size))))
                }
                offset += size
                let now = LabClock.now
                maxLag = max(maxLag, now - due)
                if !delta.isEmpty { events.append(["at": now - start - origin, "text": engine.fullRawText]) }
                if sent >= next {
                    try await sample(now - start, index)
                    let progress = long ? "Поток \(index+1)/2 · \(sent/32000) из 600 с" : "Сверяю текст · режим \(index+1)/3 · фраза \(round+1)/4"
                    await status(summary + "\n" + progress)
                    next += long ? 32000 : pcm.count
                }
            }
            _ = try engine.feedPCM(gate.feed(Data(), last: true), final: true)
            events.append(["at": LabClock.now - start - origin, "text": engine.fullRawText])
            try log("clip", ["index": index, "n": round, "complete": offset == pcm.count, "events": events,
                             "steps": engine.stepTimesMs])
            round += 1
        }
        try await sample(LabClock.now - start, index)
        try log("endStream", ["maxLag": maxLag, "wall": LabClock.now - start])
    }
}
