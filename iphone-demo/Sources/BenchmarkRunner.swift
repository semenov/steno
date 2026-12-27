import Foundation
import UIKit

struct BenchLoadEntry: Codable {
    let variant: String
    let compute: String
    let pass: Int
    let loadSec: Double
    let warmupSec: Double
    let memoryAfterLoadMB: Double
}

struct BenchAccuracyEntry: Codable {
    let id: String
    let durationSec: Double
    let hasLatin: Bool
    let rawE2E: String
    let fixedBaseOnly: String
    let fixedWithAppTerms: String
    let wallSec: Double
    let rtfX: Double
    let meanStepMs: Double
    let medianStepMs: Double
}

struct BenchTextEvent: Codable {
    let atSec: Double
    let charLen: Int
    let text: String
}

struct BenchLatencyEntry: Codable {
    let id: String
    let durationSec: Double
    let finalRawText: String
    let stopWaitSec: Double
    let events: [BenchTextEvent]
}

struct BenchStressReport: Codable {
    let variant: String
    let compute: String
    let realtimeDurationSec: Double
    let realtimeSamples: [DeviceSnapshot]
    let realtimeMeanStepMs: Double
    let realtimeP90StepMs: Double
    let maxSpeedBurnSec: Double
    let maxSpeedAudioEquivalentSec: Double
    let maxSpeedMeanStepMs: Double
    let maxSpeedSamples: [DeviceSnapshot]
}

struct FullBenchmarkReport: Codable {
    let deviceName: String
    let systemVersion: String
    let idleMemoryMB: Double
    let termsSelfCheckPassed: Bool
    let gateSelfCheckPassed: Bool
    let loads: [BenchLoadEntry]
    let accuracyFP16: [BenchAccuracyEntry]
    let accuracyINT8: [BenchAccuracyEntry]
    let latencyFP16: [BenchLatencyEntry]
    let latencyINT8: [BenchLatencyEntry]
    let stress: BenchStressReport
}

private struct BenchInputManifest: Decodable {
    struct Clip: Decodable {
        let id: String
        let file: String
        let dur: Double
        let has_latin: Bool?
    }
    let accuracy: [Clip]
    let latency: [Clip]
}

enum BenchmarkRunner {
    static func writeProgress(_ line: String) {
        let docs = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
        let url = docs.appendingPathComponent("bench_progress.txt")
        let stamped = String(format: "[%.1fs] %@\n", ProcessInfo.processInfo.systemUptime, line)
        if let data = stamped.data(using: .utf8) {
            if FileManager.default.fileExists(atPath: url.path),
               let fh = try? FileHandle(forWritingTo: url) {
                fh.seekToEndOfFile()
                fh.write(data)
                try? fh.close()
            } else {
                try? data.write(to: url)
            }
        }
        print("BENCH:", line)
    }

    static func runSelfChecks() -> (termsOK: Bool, gateOK: Bool) {
        let baseSet = TermSet()
        let baseCases: [(String, String)] = [
            ("А как Риалтайм Танслейт работает?", "А как real-time Translate работает?"),
            ("Лайф Транскрайб от Опен Аай есть", "Live Transcribe от OpenAI есть"),
            ("я в риал-тайме сейчас проверю", "я в real-time сейчас проверю"),
            ("Клод код и гитхаб", "Claude Code и GitHub"),
            ("реальный опенинг, клоун, опера, кладу", "реальный опенинг, клоун, опера, кладу")
        ]
        var termsOK = true
        for (inp, want) in baseCases where baseSet.fix(inp) != want {
            termsOK = false
        }
        let appSet = TermSet(terms: [
            StenoTerm(write: "Tailscale"), StenoTerm(write: "Docker"), StenoTerm(write: "Kubernetes"),
            StenoTerm(write: "homebase"), StenoTerm(write: "API"), StenoTerm(write: "VPN"),
            StenoTerm(write: "steno", heard: ["стена", "стен о"])
        ])
        if appSet.fix("Подними тейлскейл и докер.") != "Подними Tailscale и Docker." ||
           appSet.fix("через апи, эй пи ай и ВПН") != "через API, API и VPN" ||
           appSet.fix("дикарь стоит в доке, а поп и комета") != "дикарь стоит в доке, а поп и комета" {
            termsOK = false
        }

        func tone(seconds: Double, level: Int16) -> Data {
            let bytes = Int(seconds * 32000.0)
            var d = Data(count: bytes)
            d.withUnsafeMutableBytes { raw in
                let p = raw.bindMemory(to: Int16.self)
                for i in 0..<(bytes / 2) {
                    let v: Int16 = (i % 20 < 10) ? level : -level
                    p[i] = v.littleEndian
                }
            }
            return d
        }
        var pcm = Data()
        for part in [tone(seconds: 3, level: 40), tone(seconds: 1, level: 1000), tone(seconds: 0.5, level: 40),
                     tone(seconds: 1, level: 1000), tone(seconds: 4, level: 40), tone(seconds: 1, level: 1000),
                     tone(seconds: 2, level: 40)] {
            pcm.append(part)
        }
        let g = VoiceGate()
        var outBytes = 0
        let step = 4800
        var off = 0
        while off + step < pcm.count {
            outBytes += g.feed(pcm.subdata(in: off..<(off + step)), last: false).count
            off += step
        }
        let gateOK = (outBytes == 32000 * 77 / 10)
        return (termsOK, gateOK)
    }

    static func median(_ xs: [Double]) -> Double {
        guard !xs.isEmpty else { return 0 }
        let s = xs.sorted()
        return s[s.count / 2]
    }

    static func percentile(_ xs: [Double], _ p: Double) -> Double {
        guard !xs.isEmpty else { return 0 }
        let s = xs.sorted()
        let idx = min(s.count - 1, max(0, Int(Double(s.count - 1) * p)))
        return s[idx]
    }

    static func mean(_ xs: [Double]) -> Double {
        guard !xs.isEmpty else { return 0 }
        return xs.reduce(0, +) / Double(xs.count)
    }

    static func runAll(onStatus: @MainActor @Sendable @escaping (String) -> Void) async throws -> FullBenchmarkReport {
        let docs = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
        try? FileManager.default.removeItem(at: docs.appendingPathComponent("bench_progress.txt"))
        try? FileManager.default.removeItem(at: docs.appendingPathComponent("bench_results.json"))

        let idleMem = SystemMetrics.memoryFootprintMB()
        let (termsOK, gateOK) = runSelfChecks()
        writeProgress("Start benchmark. Idle RAM=\(String(format: "%.1f", idleMem)) MB, termsOK=\(termsOK), gateOK=\(gateOK)")

        let aux = try GigaAuxWeights()
        let benchDir = Bundle.main.bundleURL.appendingPathComponent("BenchAudio")
        let manifestData = try Data(contentsOf: benchDir.appendingPathComponent("manifest.json"))
        let manifest = try JSONDecoder().decode(BenchInputManifest.self, from: manifestData)

        let baseFixerSet = TermSet()
        let appFixerSet = TermSet(terms: TermSet.defaultAppTerms)

        var loads: [BenchLoadEntry] = []
        for variant in [GigaModelVariant.int8, GigaModelVariant.fp16] {
            guard GigaAuxWeights.findModelURL(variant: variant) != nil else { continue }
            for mode in [GigaComputeMode.ane, GigaComputeMode.gpu] {
                for pass in 1...2 {
                    await onStatus("Загрузка \(variant.rawValue) (\(mode.title)), проход \(pass)/2…")
                    writeProgress("Loading \(variant.rawValue) mode=\(mode.rawValue) pass=\(pass)")
                    var eng: GigaAMEngine? = try GigaAMEngine(aux: aux, variant: variant, computeMode: mode, warmupSteps: 2)
                    let mem = SystemMetrics.memoryFootprintMB()
                    loads.append(BenchLoadEntry(
                        variant: variant.rawValue,
                        compute: mode.rawValue,
                        pass: pass,
                        loadSec: eng!.loadSeconds,
                        warmupSec: eng!.warmupSeconds,
                        memoryAfterLoadMB: mem
                    ))
                    writeProgress(String(format: "  loaded in %.3fs (warmup %.3fs), RAM=%.1f MB", eng!.loadSeconds, eng!.warmupSeconds, mem))
                    eng = nil
                }
            }
        }

        func runAccuracySuite(variant: GigaModelVariant, mode: GigaComputeMode) async throws -> [BenchAccuracyEntry] {
            guard GigaAuxWeights.findModelURL(variant: variant) != nil else { return [] }
            let engine = try GigaAMEngine(aux: aux, variant: variant, computeMode: mode, warmupSteps: 3)
            var out: [BenchAccuracyEntry] = []
            for (idx, clip) in manifest.accuracy.enumerated() {
                await onStatus("Сверка текста \(variant.rawValue.uppercased()): \(idx + 1)/\(manifest.accuracy.count)…")
                let wav = try Data(contentsOf: benchDir.appendingPathComponent(clip.file))
                let pcm = wav.subdata(in: 44..<wav.count)
                let gate = VoiceGate()
                try engine.reset()

                let t0 = ProcessInfo.processInfo.systemUptime
                var off = 0
                while off < pcm.count {
                    let end = min(off + 4800, pcm.count)
                    let gOut = gate.feed(pcm.subdata(in: off..<end), last: false)
                    if !gOut.isEmpty {
                        _ = try engine.feedPCM(gOut, final: false)
                    }
                    off = end
                }
                let gTail = gate.feed(Data(), last: true)
                if !gTail.isEmpty {
                    _ = try engine.feedPCM(gTail, final: false)
                }
                _ = try engine.feedPCM(Data(), final: true)
                let wall = ProcessInfo.processInfo.systemUptime - t0

                let rawText = engine.fullRawText.trimmingCharacters(in: .whitespacesAndNewlines)
                let entry = BenchAccuracyEntry(
                    id: clip.id,
                    durationSec: clip.dur,
                    hasLatin: clip.has_latin ?? false,
                    rawE2E: rawText,
                    fixedBaseOnly: baseFixerSet.fix(rawText),
                    fixedWithAppTerms: appFixerSet.fix(rawText),
                    wallSec: wall,
                    rtfX: clip.dur / max(wall, 1e-4),
                    meanStepMs: mean(engine.stepTimesMs),
                    medianStepMs: median(engine.stepTimesMs)
                )
                out.append(entry)
                if (idx + 1) % 10 == 0 || idx + 1 == manifest.accuracy.count {
                    writeProgress(String(format: "Accuracy %@ [%d/%d]: %.1fx RT, step median=%.1fms", variant.rawValue, idx + 1, manifest.accuracy.count, entry.rtfX, entry.medianStepMs))
                }
            }
            return out
        }

        let accINT8 = try await runAccuracySuite(variant: .int8, mode: .ane)
        let accFP16 = try await runAccuracySuite(variant: .fp16, mode: .ane)

        func runLatencySuite(variant: GigaModelVariant, mode: GigaComputeMode, limit: Int? = nil) async throws -> [BenchLatencyEntry] {
            guard GigaAuxWeights.findModelURL(variant: variant) != nil else { return [] }
            let engine = try GigaAMEngine(aux: aux, variant: variant, computeMode: mode, warmupSteps: 3)
            let clips = limit.map { Array(manifest.latency.prefix($0)) } ?? manifest.latency
            var out: [BenchLatencyEntry] = []
            for (idx, clip) in clips.enumerated() {
                await onStatus("Живой поток 1× (\(variant.rawValue.uppercased())): \(idx + 1)/\(clips.count)…")
                let wav = try Data(contentsOf: benchDir.appendingPathComponent(clip.file))
                let pcm = wav.subdata(in: 44..<wav.count)
                let gate = VoiceGate()
                try engine.reset()

                var events: [BenchTextEvent] = []
                var full = ""
                let t0 = ProcessInfo.processInfo.systemUptime
                var off = 0
                while off < pcm.count {
                    let end = min(off + 4800, pcm.count)
                    let targetSec = Double(end) / 32000.0
                    let nowElapsed = ProcessInfo.processInfo.systemUptime - t0
                    if targetSec > nowElapsed {
                        try? await Task.sleep(nanoseconds: UInt64((targetSec - nowElapsed) * 1_000_000_000))
                    }
                    let gOut = gate.feed(pcm.subdata(in: off..<end), last: false)
                    if !gOut.isEmpty {
                        let delta = try engine.feedPCM(gOut, final: false)
                        if !delta.isEmpty {
                            full += delta
                            let at = ProcessInfo.processInfo.systemUptime - t0
                            events.append(BenchTextEvent(atSec: at, charLen: full.count, text: full))
                        }
                    }
                    off = end
                }
                let tStop = ProcessInfo.processInfo.systemUptime
                let gTail = gate.feed(Data(), last: true)
                var endDelta = ""
                if !gTail.isEmpty {
                    endDelta += try engine.feedPCM(gTail, final: false)
                }
                endDelta += try engine.feedPCM(Data(), final: true)
                let stopWait = ProcessInfo.processInfo.systemUptime - tStop
                if !endDelta.isEmpty {
                    full += endDelta
                    let at = ProcessInfo.processInfo.systemUptime - t0
                    events.append(BenchTextEvent(atSec: at, charLen: full.count, text: full))
                }
                out.append(BenchLatencyEntry(
                    id: clip.id,
                    durationSec: clip.dur,
                    finalRawText: full.trimmingCharacters(in: .whitespacesAndNewlines),
                    stopWaitSec: stopWait,
                    events: events
                ))
                writeProgress(String(format: "Latency 1x %@ [%d/%d] dur=%.1fs stopWait=%.3fs", variant.rawValue, idx + 1, clips.count, clip.dur, stopWait))
            }
            return out
        }

        let latINT8 = try await runLatencySuite(variant: .int8, mode: .ane)
        let latFP16 = try await runLatencySuite(variant: .fp16, mode: .ane, limit: 4)

        let stressVariant: GigaModelVariant = (GigaAuxWeights.findModelURL(variant: .int8) != nil) ? .int8 : .fp16
        let stressEngine = try GigaAMEngine(aux: aux, variant: stressVariant, computeMode: .ane, warmupSteps: 3)
        var allPCM = Data()
        for clip in manifest.accuracy {
            let wav = try Data(contentsOf: benchDir.appendingPathComponent(clip.file))
            allPCM.append(wav.subdata(in: 44..<wav.count))
            if allPCM.count >= 32000 * 320 { break }
        }

        guard allPCM.count >= 32000 else { throw CocoaError(.fileReadCorruptFile) }
        let targetRealtimeSec = 240.0
        var rtSamples: [DeviceSnapshot] = []
        var rtSteps: [Double] = []
        let rtStart = ProcessInfo.processInfo.systemUptime
        rtSamples.append(await SystemMetrics.snapshot(since: rtStart))
        var nextSampleAt = 20.0
        var cursor = 0
        var sentBytes = 0
        let totalRTBytes = Int(targetRealtimeSec * 32000.0)
        let gate = VoiceGate()
        try stressEngine.reset()

        writeProgress("Starting 240s 1.0x continuous dictation stress test (\(stressVariant.rawValue))...")
        while sentBytes < totalRTBytes {
            if cursor + 4800 > allPCM.count {
                cursor = 0
            }
            let chunk = allPCM.subdata(in: cursor..<(cursor + 4800))
            cursor += 4800
            sentBytes += 4800

            let targetElapsed = Double(sentBytes) / 32000.0
            let nowElapsed = ProcessInfo.processInfo.systemUptime - rtStart
            if targetElapsed > nowElapsed {
                try? await Task.sleep(nanoseconds: UInt64((targetElapsed - nowElapsed) * 1_000_000_000))
            }
            let prevCount = stressEngine.stepTimesMs.count
            let gOut = gate.feed(chunk, last: false)
            if !gOut.isEmpty {
                _ = try stressEngine.feedPCM(gOut, final: false)
            }
            if stressEngine.stepTimesMs.count > prevCount {
                rtSteps.append(contentsOf: stressEngine.stepTimesMs[prevCount...])
            }
            let elapsed = ProcessInfo.processInfo.systemUptime - rtStart
            if elapsed >= nextSampleAt {
                let snap = await SystemMetrics.snapshot(since: rtStart)
                rtSamples.append(snap)
                await onStatus(String(format: "Длинная диктовка 1×: %d/%d с · %.0f МБ · %@", Int(elapsed), Int(targetRealtimeSec), snap.memoryMB, snap.thermalState))
                writeProgress(String(format: "  RT stress t=%.0fs RAM=%.1fMB CPU=%.1f%% thermal=%@ bat=%.2f (%@)", elapsed, snap.memoryMB, snap.cpuPercent, snap.thermalState, snap.batteryLevel, snap.batteryState))
                nextSampleAt += 20.0
            }
        }
        rtSamples.append(await SystemMetrics.snapshot(since: rtStart))

        let burnDurationSec = 60.0
        let burnStart = ProcessInfo.processInfo.systemUptime
        var burnSamples: [DeviceSnapshot] = [await SystemMetrics.snapshot(since: burnStart)]
        var burnAudioBytes = 0
        var burnSteps: [Double] = []
        var nextBurnSample = 15.0
        cursor = 0
        try stressEngine.reset()
        writeProgress("Starting 60s max-speed heavy thermal burn...")
        while ProcessInfo.processInfo.systemUptime - burnStart < burnDurationSec {
            if cursor + 32000 > allPCM.count {
                cursor = 0
                try stressEngine.reset()
            }
            let prevCount = stressEngine.stepTimesMs.count
            _ = try stressEngine.feedPCM(allPCM.subdata(in: cursor..<(cursor + 32000)), final: false)
            cursor += 32000
            burnAudioBytes += 32000
            if stressEngine.stepTimesMs.count > prevCount {
                burnSteps.append(contentsOf: stressEngine.stepTimesMs[prevCount...])
            }
            let elapsed = ProcessInfo.processInfo.systemUptime - burnStart
            if elapsed >= nextBurnSample {
                let snap = await SystemMetrics.snapshot(since: burnStart)
                burnSamples.append(snap)
                await onStatus(String(format: "Нагрузочный прогон: %d/60 с · %@", Int(elapsed), snap.thermalState))
                writeProgress(String(format: "  Burn t=%.0fs audio=%.0fs RAM=%.1fMB thermal=%@ bat=%.2f", elapsed, Double(burnAudioBytes)/32000.0, snap.memoryMB, snap.thermalState, snap.batteryLevel))
                nextBurnSample += 15.0
            }
        }
        burnSamples.append(await SystemMetrics.snapshot(since: burnStart))

        let stressReport = BenchStressReport(
            variant: stressVariant.rawValue,
            compute: GigaComputeMode.ane.rawValue,
            realtimeDurationSec: burnStart - rtStart,
            realtimeSamples: rtSamples,
            realtimeMeanStepMs: mean(rtSteps),
            realtimeP90StepMs: percentile(rtSteps, 0.9),
            maxSpeedBurnSec: ProcessInfo.processInfo.systemUptime - burnStart,
            maxSpeedAudioEquivalentSec: Double(burnAudioBytes) / 32000.0,
            maxSpeedMeanStepMs: mean(burnSteps),
            maxSpeedSamples: burnSamples
        )

        let report = FullBenchmarkReport(
            deviceName: await MainActor.run { UIDevice.current.name },
            systemVersion: await MainActor.run { UIDevice.current.systemVersion },
            idleMemoryMB: idleMem,
            termsSelfCheckPassed: termsOK,
            gateSelfCheckPassed: gateOK,
            loads: loads,
            accuracyFP16: accFP16,
            accuracyINT8: accINT8,
            latencyFP16: latFP16,
            latencyINT8: latINT8,
            stress: stressReport
        )

        let enc = JSONEncoder()
        enc.outputFormatting = [.prettyPrinted, .sortedKeys]
        let outData = try enc.encode(report)
        try outData.write(to: docs.appendingPathComponent("bench_results.json"), options: .atomic)
        writeProgress("BENCHMARK_COMPLETE")
        await onStatus("Замеры завершены и сохранены.")
        return report
    }
}
