import Accelerate
import CoreML
import Foundation

enum GigaModelVariant: String, CaseIterable, Identifiable, Codable {
    case int8 = "int8"
    case fp16 = "fp16"

    var id: String { rawValue }

    var title: String {
        switch self {
        case .int8: return "GigaAM v4 INT8 (246 МБ)"
        case .fp16: return "GigaAM v4 FP16 (483 МБ)"
        }
    }

    var shortTitle: String {
        switch self {
        case .int8: return "INT8 · 246 МБ"
        case .fp16: return "FP16 · 483 МБ"
        }
    }

    var folderName: String {
        switch self {
        case .int8: return "GigaAMv4Step_int8.mlmodelc"
        case .fp16: return "GigaAMv4Step_fp16.mlmodelc"
        }
    }
}

enum GigaComputeMode: String, CaseIterable, Identifiable, Codable {
    case gpu = "cpuAndGPU"
    case ane = "all"

    var id: String { rawValue }

    var title: String {
        switch self {
        case .gpu: return "GPU + CPU"
        case .ane: return "Neural Engine"
        }
    }

    var mlUnits: MLComputeUnits {
        switch self {
        case .gpu: return .cpuAndGPU
        case .ane: return .all
        }
    }
}

final class GigaAuxWeights {
    let wCos: [Float]      // [320, 161]
    let wSin: [Float]      // [320, 161]
    let fb: [Float]        // [161, 64]
    let embedW: [Float]    // [1025, 320]
    let lstmWIH: [Float]   // [1280, 320]
    let lstmWHH: [Float]   // [1280, 320]
    let lstmB: [Float]     // [1280]
    let predW: [Float]     // [320, 320]
    let predB: [Float]     // [320]
    let joinW: [Float]     // [1025, 320]
    let joinB: [Float]     // [1025]

    let vocab: [String]
    let blankID: Int
    let maxSymbols: Int

    private struct VocabMeta: Decodable {
        let vocab: [String]
        let blank_id: Int
        let max_symbols: Int
    }

    init() throws {
        guard let auxURL = Self.findResource(name: "gigaam_v4_aux", ext: "bin"),
              let vocabURL = Self.findResource(name: "gigaam_v4_vocab", ext: "json") else {
            throw NSError(domain: "GigaAM", code: 1, userInfo: [NSLocalizedDescriptionKey: "Не найдены вспомогательные веса gigaam_v4_aux.bin"])
        }

        let vocabData = try Data(contentsOf: vocabURL)
        let meta = try JSONDecoder().decode(VocabMeta.self, from: vocabData)
        self.vocab = meta.vocab
        self.blankID = meta.blank_id
        self.maxSymbols = meta.max_symbols

        let data = try Data(contentsOf: auxURL, options: .mappedIfSafe)
        var offset = 0
        func readU32() -> Int {
            let v = data.withUnsafeBytes { ptr -> UInt32 in
                var out: UInt32 = 0
                memcpy(&out, ptr.baseAddress!.advanced(by: offset), 4)
                return UInt32(littleEndian: out)
            }
            offset += 4
            return Int(v)
        }
        guard data.count > 12,
              String(data: data.subdata(in: 0..<8), encoding: .ascii) == "GIGA4AUX" else {
            throw NSError(domain: "GigaAM", code: 2, userInfo: [NSLocalizedDescriptionKey: "Повреждён заголовок gigaam_v4_aux.bin"])
        }
        offset = 8
        let numArrays = readU32()
        guard numArrays == 11 else {
            throw NSError(domain: "GigaAM", code: 3, userInfo: [NSLocalizedDescriptionKey: "Неверное число тензоров в aux.bin: \(numArrays)"])
        }
        var arrays: [[Float]] = []
        arrays.reserveCapacity(11)
        for _ in 0..<numArrays {
            let ndim = readU32()
            var count = 1
            for _ in 0..<ndim {
                count *= readU32()
            }
            var arr = [Float](repeating: 0, count: count)
            let byteCount = count * 4
            data.withUnsafeBytes { raw in
                _ = arr.withUnsafeMutableBytes { dst in
                    memcpy(dst.baseAddress!, raw.baseAddress!.advanced(by: offset), byteCount)
                }
            }
            offset += byteCount
            arrays.append(arr)
        }
        self.wCos = arrays[0]
        self.wSin = arrays[1]
        self.fb = arrays[2]
        self.embedW = arrays[3]
        self.lstmWIH = arrays[4]
        self.lstmWHH = arrays[5]
        self.lstmB = arrays[6]
        self.predW = arrays[7]
        self.predB = arrays[8]
        self.joinW = arrays[9]
        self.joinB = arrays[10]
    }

    static func findResource(name: String, ext: String) -> URL? {
        if let u = Bundle.main.url(forResource: name, withExtension: ext) {
            return u
        }
        let docs = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
        let candidate = docs.appendingPathComponent("Models/\(name).\(ext)")
        if FileManager.default.fileExists(atPath: candidate.path) {
            return candidate
        }
        return nil
    }

    static func findModelURL(variant: GigaModelVariant) -> URL? {
        let docs = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
        let inDocs = docs.appendingPathComponent("Models/\(variant.folderName)")
        if FileManager.default.fileExists(atPath: inDocs.path) {
            return inDocs
        }
        let base = (variant.folderName as NSString).deletingPathExtension
        if let inBundle = Bundle.main.url(forResource: base, withExtension: "mlmodelc") {
            return inBundle
        }
        return nil
    }

    func decode(tokens: [Int]) -> String {
        var out = ""
        out.reserveCapacity(tokens.count * 3)
        for t in tokens where t >= 0 && t < vocab.count {
            let p = vocab[t]
            if p != "<unk>" {
                out.append(p)
            }
        }
        out = out.replacingOccurrences(of: "\u{2581}", with: " ")
        if out.hasPrefix(" ") {
            out.removeFirst()
        }
        return out
    }
}

final class GigaAMEngine {
    let aux: GigaAuxWeights
    let variant: GigaModelVariant
    let computeMode: GigaComputeMode
    let model: MLModel
    let loadSeconds: Double
    let warmupSeconds: Double

    private var wave: [Float] = []
    private var pendingMel: [Float] = []
    private var pendingMelFrames: Int = 0

    private var melInput: MLMultiArray!
    private var melLenInput: MLMultiArray!
    private var stateTensors: [String: MLMultiArray] = [:]

    private var prevToken: Int?
    private var lstmH = [Float](repeating: 0, count: 320)
    private var lstmC = [Float](repeating: 0, count: 320)
    private var cachedPredProj: [Float]?
    private var cachedNextH: [Float]?
    private var cachedNextC: [Float]?
    private(set) var tokens: [Int] = []
    private var published: String = ""

    private(set) var stepTimesMs: [Double] = []

    init(aux: GigaAuxWeights, variant: GigaModelVariant, computeMode: GigaComputeMode, warmupSteps: Int = 2) throws {
        self.aux = aux
        self.variant = variant
        self.computeMode = computeMode

        guard let modelURL = GigaAuxWeights.findModelURL(variant: variant) else {
            throw NSError(domain: "GigaAM", code: 4, userInfo: [NSLocalizedDescriptionKey: "Модель \(variant.folderName) не найдена в Documents/Models"])
        }

        let cfg = MLModelConfiguration()
        cfg.computeUnits = computeMode.mlUnits

        let t0 = ProcessInfo.processInfo.systemUptime
        self.model = try MLModel(contentsOf: modelURL, configuration: cfg)
        let tLoaded = ProcessInfo.processInfo.systemUptime
        self.loadSeconds = tLoaded - t0

        try allocateInitialState()

        for _ in 0..<max(1, warmupSteps) {
            _ = try runStep(frameOffset: 0, validMelFrames: 64, sourceFrames: nil)
        }
        self.warmupSeconds = ProcessInfo.processInfo.systemUptime - tLoaded
        try reset()
    }

    private static func makeZeroArray(shape: [NSNumber], dataType: MLMultiArrayDataType) throws -> MLMultiArray {
        let arr = try MLMultiArray(shape: shape, dataType: dataType)
        let elemSize: Int = (dataType == .float16) ? 2 : 4
        let totalAllocated = arr.strides[0].intValue * arr.shape[0].intValue
        memset(arr.dataPointer, 0, max(arr.count, totalAllocated) * elemSize)
        return arr
    }

    private func allocateInitialState() throws {
        melInput = try Self.makeZeroArray(shape: [1, 64, 64], dataType: .float32)
        melLenInput = try Self.makeZeroArray(shape: [1], dataType: .int32)
        stateTensors = [
            "position": try Self.makeZeroArray(shape: [1], dataType: .int32),
            "cache_valid": try Self.makeZeroArray(shape: [1], dataType: .int32),
            "f0": try Self.makeZeroArray(shape: [1, 1, 2, 64], dataType: .float32),
            "f1": try Self.makeZeroArray(shape: [1, 16, 1, 64], dataType: .float32),
            "f2": try Self.makeZeroArray(shape: [1, 32, 1, 31], dataType: .float32),
            "f3": try Self.makeZeroArray(shape: [1, 64, 2, 15], dataType: .float32),
            "outer_qvm": try Self.makeZeroArray(shape: [8, 3, 32, 768], dataType: .float32),
            "outer_conv": try Self.makeZeroArray(shape: [8, 768, 2], dataType: .float32),
            "mid_qv": try Self.makeZeroArray(shape: [11, 2, 16, 1024], dataType: .float32),
        ]
    }

    func reset() throws {
        wave.removeAll(keepingCapacity: true)
        pendingMel.removeAll(keepingCapacity: true)
        pendingMelFrames = 0
        try allocateInitialState()
        prevToken = nil
        for i in 0..<320 {
            lstmH[i] = 0
            lstmC[i] = 0
        }
        cachedPredProj = nil
        cachedNextH = nil
        cachedNextC = nil
        tokens.removeAll(keepingCapacity: true)
        published = ""
        stepTimesMs.removeAll(keepingCapacity: true)
    }

    private func extractMel(_ newSamples: [Float]) {
        if !newSamples.isEmpty {
            wave.append(contentsOf: newSamples)
        }
        let nFFT = 320
        let hop = 160
        guard wave.count >= nFFT else { return }
        let frames = (wave.count - nFFT) / hop + 1
        guard frames > 0 else { return }

        var win = [Float](repeating: 0, count: frames * nFFT)
        wave.withUnsafeBufferPointer { wPtr in
            win.withUnsafeMutableBufferPointer { dstPtr in
                let srcBase = wPtr.baseAddress!
                let dstBase = dstPtr.baseAddress!
                for f in 0..<frames {
                    memcpy(dstBase.advanced(by: f * nFFT), srcBase.advanced(by: f * hop), nFFT * 4)
                }
            }
        }
        let consumed = frames * hop
        wave.removeFirst(consumed)

        let nFreqs = 161
        var re = [Float](repeating: 0, count: frames * nFreqs)
        var im = [Float](repeating: 0, count: frames * nFreqs)

        vDSP_mmul(win, 1, aux.wCos, 1, &re, 1, vDSP_Length(frames), vDSP_Length(nFreqs), vDSP_Length(nFFT))
        vDSP_mmul(win, 1, aux.wSin, 1, &im, 1, vDSP_Length(frames), vDSP_Length(nFreqs), vDSP_Length(nFFT))

        let countFreq = frames * nFreqs
        var re2 = [Float](repeating: 0, count: countFreq)
        var im2 = [Float](repeating: 0, count: countFreq)
        vDSP_vsq(re, 1, &re2, 1, vDSP_Length(countFreq))
        vDSP_vsq(im, 1, &im2, 1, vDSP_Length(countFreq))
        vDSP_vadd(re2, 1, im2, 1, &re2, 1, vDSP_Length(countFreq))

        let nMels = 64
        var mel = [Float](repeating: 0, count: frames * nMels)
        vDSP_mmul(re2, 1, aux.fb, 1, &mel, 1, vDSP_Length(frames), vDSP_Length(nMels), vDSP_Length(nFreqs))

        var low: Float = 1e-9
        var high: Float = 1e9
        let totalMel = frames * nMels
        var clamped = [Float](repeating: 0, count: totalMel)
        vDSP_vclip(mel, 1, &low, &high, &clamped, 1, vDSP_Length(totalMel))
        var n32 = Int32(totalMel)
        var logMel = [Float](repeating: 0, count: totalMel)
        vvlogf(&logMel, clamped, &n32)

        pendingMel.append(contentsOf: logMel)
        pendingMelFrames += frames
    }

    private func lstmStep(tokenID: Int?) -> ([Float], [Float], [Float]) {
        var x = [Float](repeating: 0, count: 320)
        if let tid = tokenID, tid != aux.blankID {
            let off = tid * 320
            for i in 0..<320 {
                x[i] = aux.embedW[off + i]
            }
        }
        var gatesIH = [Float](repeating: 0, count: 1280)
        var gatesHH = [Float](repeating: 0, count: 1280)
        vDSP_mmul(aux.lstmWIH, 1, x, 1, &gatesIH, 1, 1280, 1, 320)
        vDSP_mmul(aux.lstmWHH, 1, lstmH, 1, &gatesHH, 1, 1280, 1, 320)

        var gates = [Float](repeating: 0, count: 1280)
        vDSP_vadd(gatesIH, 1, gatesHH, 1, &gates, 1, 1280)
        vDSP_vadd(gates, 1, aux.lstmB, 1, &gates, 1, 1280)

        var nextC = [Float](repeating: 0, count: 320)
        var nextH = [Float](repeating: 0, count: 320)
        @inline(__always) func sigmoid(_ z: Float) -> Float {
            let c = min(max(z, -40.0), 40.0)
            return 1.0 / (1.0 + expf(-c))
        }
        for k in 0..<320 {
            let ig = sigmoid(gates[k])
            let fg = sigmoid(gates[320 + k])
            let gg = tanhf(gates[640 + k])
            let og = sigmoid(gates[960 + k])
            let c = fg * lstmC[k] + ig * gg
            nextC[k] = c
            nextH[k] = og * tanhf(c)
        }

        var proj = [Float](repeating: 0, count: 320)
        vDSP_mmul(aux.predW, 1, nextH, 1, &proj, 1, 320, 1, 320)
        vDSP_vadd(proj, 1, aux.predB, 1, &proj, 1, 320)
        return (proj, nextH, nextC)
    }

    private func decodeRNNT(encProjArr: MLMultiArray, validFrames: Int) {
        guard validFrames > 0 else { return }
        let s1 = encProjArr.strides[1].intValue
        let s2 = encProjArr.strides[2].intValue
        let isFP16 = (encProjArr.dataType == .float16)

        var encFrames = [Float](repeating: 0, count: validFrames * 320)
        if isFP16 {
            let ptr16 = encProjArr.dataPointer.assumingMemoryBound(to: Float16.self)
            for t in 0..<validFrames {
                let rowBase = t * s1
                let dstBase = t * 320
                for d in 0..<320 {
                    encFrames[dstBase + d] = Float(ptr16[rowBase + d * s2])
                }
            }
        } else {
            let ptr32 = encProjArr.dataPointer.assumingMemoryBound(to: Float.self)
            if s1 == 320 && s2 == 1 {
                memcpy(&encFrames, ptr32, validFrames * 320 * 4)
            } else {
                for t in 0..<validFrames {
                    let rowBase = t * s1
                    let dstBase = t * 320
                    for d in 0..<320 {
                        encFrames[dstBase + d] = ptr32[rowBase + d * s2]
                    }
                }
            }
        }

        var jointH = [Float](repeating: 0, count: 320)
        var logits = [Float](repeating: 0, count: 1025)
        let vocabCount = vDSP_Length(1025)

        var t = 0
        var repeats = 0
        while t < validFrames {
            if cachedPredProj == nil {
                let (p, nh, nc) = lstmStep(tokenID: prevToken)
                cachedPredProj = p
                cachedNextH = nh
                cachedNextC = nc
            }
            let pred = cachedPredProj!
            let encOff = t * 320
            for d in 0..<320 {
                let v = encFrames[encOff + d] + pred[d]
                jointH[d] = v > 0 ? v : 0
            }
            vDSP_mmul(aux.joinW, 1, jointH, 1, &logits, 1, vocabCount, 1, 320)
            vDSP_vadd(logits, 1, aux.joinB, 1, &logits, 1, vocabCount)

            var maxVal: Float = -.infinity
            var maxIdx: vDSP_Length = 0
            vDSP_maxvi(logits, 1, &maxVal, &maxIdx, vocabCount)
            let tok = Int(maxIdx)

            if tok == aux.blankID {
                t += 1
                repeats = 0
            } else {
                tokens.append(tok)
                prevToken = tok
                lstmH = cachedNextH!
                lstmC = cachedNextC!
                cachedPredProj = nil
                cachedNextH = nil
                cachedNextC = nil
                repeats += 1
                if repeats >= aux.maxSymbols {
                    t += 1
                    repeats = 0
                }
            }
        }
    }

    @discardableResult
    private func runStep(frameOffset: Int, validMelFrames: Int, sourceFrames: [Float]?) throws -> Double {
        let s1 = melInput.strides[1].intValue
        let s2 = melInput.strides[2].intValue
        let dst = melInput.dataPointer.assumingMemoryBound(to: Float.self)
        let totalAlloc = melInput.strides[0].intValue * melInput.shape[0].intValue
        memset(dst, 0, max(64 * 64, totalAlloc) * 4)

        if let src = sourceFrames {
            src.withUnsafeBufferPointer { srcPtr in
                let base = srcPtr.baseAddress!.advanced(by: frameOffset * 64)
                for t in 0..<validMelFrames {
                    let framePtr = base.advanced(by: t * 64)
                    for m in 0..<64 {
                        dst[m * s1 + t * s2] = framePtr[m]
                    }
                }
            }
        }

        melLenInput.dataPointer.assumingMemoryBound(to: Int32.self)[0] = Int32(validMelFrames)

        var dict: [String: Any] = [
            "mel": melInput!,
            "mel_length": melLenInput!,
        ]
        for (k, v) in stateTensors {
            dict[k] = v
        }
        let provider = try MLDictionaryFeatureProvider(dictionary: dict)

        let t0 = ProcessInfo.processInfo.systemUptime
        let out = try model.prediction(from: provider)
        let stepMs = (ProcessInfo.processInfo.systemUptime - t0) * 1000.0
        stepTimesMs.append(stepMs)

        stateTensors["position"] = out.featureValue(for: "next_position")!.multiArrayValue!
        stateTensors["cache_valid"] = out.featureValue(for: "next_cache_valid")!.multiArrayValue!
        for k in ["f0", "f1", "f2", "f3", "outer_qvm", "outer_conv", "mid_qv"] {
            stateTensors[k] = out.featureValue(for: "next_" + k)!.multiArrayValue!
        }

        let encLenArr = out.featureValue(for: "enc_len")!.multiArrayValue!
        let encLen: Int
        if encLenArr.dataType == .int32 {
            encLen = Int(encLenArr.dataPointer.assumingMemoryBound(to: Int32.self)[0])
        } else {
            encLen = encLenArr[0].intValue
        }
        if encLen > 0, let encProj = out.featureValue(for: "enc_proj")?.multiArrayValue {
            decodeRNNT(encProjArr: encProj, validFrames: min(16, encLen))
        }
        return stepMs
    }

    func feedPCM(_ pcm: Data, final: Bool = false) throws -> String {
        if !pcm.isEmpty {
            let nSamples = pcm.count / 2
            var floats = [Float](repeating: 0, count: nSamples)
            pcm.withUnsafeBytes { raw in
                let i16 = raw.bindMemory(to: Int16.self)
                for i in 0..<nSamples {
                    floats[i] = Float(Int16(littleEndian: i16[i])) / 32768.0
                }
            }
            extractMel(floats)
        }

        var consumedFrames = 0
        while pendingMelFrames - consumedFrames >= 64 {
            try runStep(frameOffset: consumedFrames, validMelFrames: 64, sourceFrames: pendingMel)
            consumedFrames += 64
        }
        if consumedFrames > 0 {
            pendingMel.removeFirst(consumedFrames * 64)
            pendingMelFrames -= consumedFrames
        }

        if final && pendingMelFrames > 0 {
            let rem = pendingMelFrames
            try runStep(frameOffset: 0, validMelFrames: rem, sourceFrames: pendingMel)
            pendingMel.removeAll(keepingCapacity: true)
            pendingMelFrames = 0
        }

        var full = aux.decode(tokens: tokens)
        if !final {
            while full.hasSuffix("\u{FFFD}") {
                full.removeLast()
            }
        }
        let delta: String
        if full.count >= published.count && full.hasPrefix(published) {
            delta = String(full.dropFirst(published.count))
        } else {
            delta = full
        }
        published = full
        return delta
    }

    var fullRawText: String { published }
}
