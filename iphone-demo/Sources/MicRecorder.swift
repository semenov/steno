import AVFoundation
import Foundation

final class MicRecorder {
    private let engine = AVAudioEngine()
    private var converter: AVAudioConverter?
    private var pcmBuffer = Data()
    private var isRunning = false

    /// 0.15 s at 16 kHz mono 16-bit = 4800 bytes (exact Hegemon dictation chunk step)
    private let chunkBytes = 4800

    func start(onChunk: @escaping (Data, Double) -> Void) throws {
        guard !isRunning else { return }
        let session = AVAudioSession.sharedInstance()
        // Pure .record category: never plays audio through speakers
        try session.setCategory(.record, mode: .measurement, options: [])
        try session.setPreferredSampleRate(16000)
        try session.setPreferredIOBufferDuration(0.05)
        try session.setActive(true, options: [])

        let input = engine.inputNode
        let inFormat = input.outputFormat(forBus: 0)
        guard let outFormat = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16000, channels: 1, interleaved: true),
              let conv = AVAudioConverter(from: inFormat, to: outFormat) else {
            throw NSError(domain: "MicRecorder", code: 1, userInfo: [NSLocalizedDescriptionKey: "Не удалось настроить формат микрофона 16 кГц"])
        }
        self.converter = conv
        self.pcmBuffer.removeAll(keepingCapacity: true)

        input.removeTap(onBus: 0)
        input.installTap(onBus: 0, bufferSize: 2048, format: inFormat) { [weak self] buffer, _ in
            guard let self, let conv = self.converter else { return }
            let ratio = 16000.0 / inFormat.sampleRate
            let cap = AVAudioFrameCount(Double(buffer.frameLength) * ratio + 64)
            guard let outBuf = AVAudioPCMBuffer(pcmFormat: outFormat, frameCapacity: cap) else { return }

            var consumed = false
            var convErr: NSError?
            conv.convert(to: outBuf, error: &convErr) { _, outStatus in
                if consumed {
                    outStatus.pointee = .noDataNow
                    return nil
                }
                consumed = true
                outStatus.pointee = .haveData
                return buffer
            }
            guard convErr == nil, outBuf.frameLength > 0, let ch = outBuf.int16ChannelData else { return }
            let byteCount = Int(outBuf.frameLength) * 2
            let raw = Data(bytes: ch[0], count: byteCount)
            self.pcmBuffer.append(raw)

            while self.pcmBuffer.count >= self.chunkBytes {
                let piece = self.pcmBuffer.subdata(in: 0..<self.chunkBytes)
                self.pcmBuffer.removeFirst(self.chunkBytes)
                let db = VoiceGate.loudness(piece)
                onChunk(piece, db)
            }
        }

        engine.prepare()
        try engine.start()
        isRunning = true
    }

    func stop() -> Data {
        guard isRunning else { return Data() }
        engine.inputNode.removeTap(onBus: 0)
        engine.stop()
        isRunning = false
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        let rem = pcmBuffer
        pcmBuffer.removeAll()
        return rem
    }
}
