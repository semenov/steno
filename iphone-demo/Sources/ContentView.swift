import SwiftUI
import UIKit

@MainActor
final class StenoLabViewModel: ObservableObject {
    @Published var selectedVariant: GigaModelVariant = .int8
    @Published var selectedCompute: GigaComputeMode = .ane
    @Published var applyTerms: Bool = false
    @Published var useVoiceGate: Bool = true

    @Published var tick = LabClock.now
    @Published var started = LabClock.now
    @Published var lastTest = ""
    @Published var statusText: String = "Готов к загрузке модели"
    @Published var isLoadingModel: Bool = false
    @Published var isRecording: Bool = false
    @Published var isBenchmarking: Bool = false

    @Published var transcript: String = ""
    @Published var levelDB: Double = -70.0
    @Published var recordingSeconds: Double = 0.0

    @Published var loadSec: Double?
    @Published var lastStepMs: Double?
    @Published var stopToFinalMs: Double?
    @Published var memoryMB: Double = SystemMetrics.memoryFootprintMB()
    @Published var thermalText: String = SystemMetrics.thermalRussian(ProcessInfo.processInfo.thermalState)

    nonisolated(unsafe) private var aux: GigaAuxWeights?
    nonisolated(unsafe) private var engine: GigaAMEngine?
    private let recorder = MicRecorder()
    nonisolated(unsafe) private let gate = VoiceGate()
    nonisolated(unsafe) private var fixer = TermFixer(terms: TermSet(terms: TermSet.defaultAppTerms))
    private var recStartTime: TimeInterval = 0
    private var timer: Timer?
    private var didStartOnce = false

    private let workQueue = DispatchQueue(label: "ai.semenov.stenolab.infer", qos: .userInitiated)

    func onAppear() {
        guard !didStartOnce else { return }
        didStartOnce = true

        started = LabClock.start
        timer = Timer.scheduledTimer(withTimeInterval: 1.0, repeats: true) { [weak self] _ in
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.tick = LabClock.now
                self.memoryMB = SystemMetrics.memoryFootprintMB()
                self.thermalText = SystemMetrics.thermalRussian(ProcessInfo.processInfo.thermalState)
                if self.isRecording {
                    self.recordingSeconds = ProcessInfo.processInfo.systemUptime - self.recStartTime
                }
            }
        }

        if CommandLine.arguments.contains("-fpProbe") {
            selectedVariant = .fp16
            selectedCompute = CommandLine.arguments.contains("-gpuFirst") ? .gpu : .ane
            isBenchmarking = true
            let probe = FPProbe(first: selectedCompute)
            Task {
                do {
                    try await probe.run { self.statusText = $0 }
                    lastTest = String(format: "Тест завершён за %.1f с", LabClock.now - started)
                    isBenchmarking = false
                    reloadModel()
                } catch {
                    isBenchmarking = false
                    statusText = error.localizedDescription
                    try? probe.log("error", ["message": error.localizedDescription])
                }
            }
        } else if CommandLine.arguments.contains("-autobench") {
            startBenchmark()
        } else {
            selectedVariant = GigaAuxWeights.findModelURL(variant: .fp16) == nil ? .int8 : .fp16
            reloadModel(initial: true)
        }
    }

    func reloadModel(initial: Bool = false) {
        guard !isLoadingModel && !isRecording && !isBenchmarking else { return }
        if !initial { started = LabClock.now }
        let variant = selectedVariant
        let compute = selectedCompute
        isLoadingModel = true
        statusText = "Читаю словарь и данные модели"
        engine = nil

        workQueue.async { [weak self] in
            do {
                let loadedAux: GigaAuxWeights
                if let existing = self?.aux {
                    loadedAux = existing
                } else {
                    loadedAux = try GigaAuxWeights()
                }
                DispatchQueue.main.async { [weak self] in
                    self?.statusText = "Загружаю и подготавливаю модель в Core ML"
                }
                let eng = try GigaAMEngine(aux: loadedAux, variant: variant, computeMode: compute, warmupSteps: 2) { [weak self] seconds in
                    DispatchQueue.main.async { [weak self] in
                        self?.statusText = String(format: "Подготовка %.2f с · прогреваю модель", seconds)
                    }
                }
                DispatchQueue.main.async {
                    guard let self else { return }
                    self.aux = loadedAux
                    self.engine = eng
                    let totalLoad = LabClock.now - self.started
                    self.loadSec = totalLoad
                    self.isLoadingModel = false
                    self.memoryMB = SystemMetrics.memoryFootprintMB()
                    self.statusText = String(format: "Можно диктовать · всего %.2f с\nПодготовка %.2f с · прогрев %.2f с", totalLoad, eng.loadSeconds, eng.warmupSeconds)
                }
            } catch {
                DispatchQueue.main.async {
                    guard let self else { return }
                    self.isLoadingModel = false
                    self.statusText = "Ошибка: \(error.localizedDescription)"
                }
            }
        }
    }

    func toggleRecording() {
        if isRecording {
            stopRecording()
        } else {
            startRecording()
        }
    }

    private func startRecording() {
        guard let eng = engine, !isLoadingModel, !isBenchmarking else {
            reloadModel()
            return
        }
        transcript = ""
        stopToFinalMs = nil
        lastStepMs = nil
        recordingSeconds = 0
        recStartTime = ProcessInfo.processInfo.systemUptime
        let termsEnabled = applyTerms
        let gateEnabled = useVoiceGate

        workQueue.sync {
            try? eng.reset()
            gate.reset()
            fixer = TermFixer(terms: termsEnabled ? TermSet(terms: TermSet.defaultAppTerms) : TermSet())
        }

        do {
            try recorder.start { [weak self] chunk, db in
                guard let self else { return }
                DispatchQueue.main.async {
                    self.levelDB = db
                }
                self.workQueue.async { [weak self] in
                    guard let self, let eng = self.engine else { return }
                    let toFeed = gateEnabled ? self.gate.feed(chunk, last: false) : chunk
                    guard !toFeed.isEmpty else { return }
                    let prevSteps = eng.stepTimesMs.count
                    if let delta = try? eng.feedPCM(toFeed, final: false), !delta.isEmpty {
                        if termsEnabled {
                            self.fixer.add(delta)
                            let fixed = self.fixer.text
                            DispatchQueue.main.async { self.transcript = fixed }
                        } else {
                            let raw = eng.fullRawText.trimmingCharacters(in: .whitespacesAndNewlines)
                            DispatchQueue.main.async { self.transcript = raw }
                        }
                    }
                    if eng.stepTimesMs.count > prevSteps, let lastMs = eng.stepTimesMs.last {
                        DispatchQueue.main.async { self.lastStepMs = lastMs }
                    }
                }
            }
            isRecording = true
            statusText = "Слушаю локально на iPhone…"
        } catch {
            statusText = "Микрофон: \(error.localizedDescription)"
        }
    }

    private func stopRecording() {
        guard isRecording else { return }
        let rem = recorder.stop()
        isRecording = false
        levelDB = -70.0
        let tStop = ProcessInfo.processInfo.systemUptime
        let termsEnabled = applyTerms
        let gateEnabled = useVoiceGate

        workQueue.async { [weak self] in
            guard let self, let eng = self.engine else { return }
            if !rem.isEmpty {
                let piece = gateEnabled ? self.gate.feed(rem, last: false) : rem
                if !piece.isEmpty, let d = try? eng.feedPCM(piece, final: false), termsEnabled {
                    self.fixer.add(d)
                }
            }
            if gateEnabled {
                let tail = self.gate.feed(Data(), last: true)
                if !tail.isEmpty, let d = try? eng.feedPCM(tail, final: false), termsEnabled {
                    self.fixer.add(d)
                }
            }
            if let d = try? eng.feedPCM(Data(), final: true), termsEnabled {
                self.fixer.add(d)
            }
            let finalTxt = termsEnabled
                ? self.fixer.text
                : eng.fullRawText.trimmingCharacters(in: .whitespacesAndNewlines)
            let waitMs = (ProcessInfo.processInfo.systemUptime - tStop) * 1000.0
            let stepMed = BenchmarkRunner.median(eng.stepTimesMs)
            DispatchQueue.main.async {
                self.transcript = finalTxt
                self.stopToFinalMs = waitMs
                if stepMed > 0 { self.lastStepMs = stepMed }
                self.statusText = String(format: "Готово · финал за %.0f мс", waitMs)
            }
        }
    }

    func startBenchmark() {
        guard !isBenchmarking && !isRecording else { return }
        isBenchmarking = true
        engine = nil
        statusText = "Запуск полного набора замеров…"
        let box = WeakBox(self)
        Task.detached(priority: .userInitiated) {
            do {
                _ = try await BenchmarkRunner.runAll { msg in
                    box.value?.statusText = msg
                    box.value?.memoryMB = SystemMetrics.memoryFootprintMB()
                    box.value?.thermalText = SystemMetrics.thermalRussian(ProcessInfo.processInfo.thermalState)
                }
                await MainActor.run {
                    if let vm = box.value {
                        vm.lastTest = String(format: "Тест завершён за %.1f с", LabClock.now - vm.started)
                        vm.isBenchmarking = false
                        vm.reloadModel()
                    }
                }
            } catch {
                BenchmarkRunner.writeProgress("BENCHMARK_ERROR: \(error.localizedDescription)")
                await MainActor.run {
                    box.value?.isBenchmarking = false
                    box.value?.statusText = "Ошибка замера: \(error.localizedDescription)"
                }
            }
        }
    }
}

private final class WeakBox<T: AnyObject>: @unchecked Sendable {
    weak var value: T?
    init(_ value: T) { self.value = value }
}

struct ContentView: View {
    @ObservedObject var vm: StenoLabViewModel

    private let bg = Color(red: 0x16 / 255.0, green: 0x16 / 255.0, blue: 0x18 / 255.0)
    private let surface = Color(red: 0x21 / 255.0, green: 0x21 / 255.0, blue: 0x25 / 255.0)
    private let raised = Color(red: 0x2C / 255.0, green: 0x2C / 255.0, blue: 0x31 / 255.0)
    private let mint = Color(red: 0x5C / 255.0, green: 0xF2 / 255.0, blue: 0xCF / 255.0)
    private let violet = Color(red: 0x9D / 255.0, green: 0x8C / 255.0, blue: 0xFF / 255.0)
    private let pink = Color(red: 0xFF / 255.0, green: 0x6B / 255.0, blue: 0xA8 / 255.0)

    var body: some View {
        ZStack {
            bg.ignoresSafeArea()

            VStack(spacing: 14) {
                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 8) {
                            Circle()
                                .fill(vm.isRecording ? pink : (vm.isLoadingModel || vm.isBenchmarking ? violet : mint))
                                .frame(width: 9, height: 9)
                            Text("Steno Lab · на iPhone")
                                .font(.system(size: 19, weight: .bold))
                                .foregroundColor(.white)
                        }
                        Text(vm.statusText)
                            .font(.system(size: 13))
                            .foregroundColor(Color.white.opacity(0.65))
                            .fixedSize(horizontal: false, vertical: true)
                        if vm.isLoadingModel || vm.isBenchmarking {
                            Group {
                                let seconds = max(0, Int(vm.tick - vm.started))
                                Text("\(vm.isBenchmarking ? "Идёт тест" : "Жду модель") · \(seconds) с · диктовка на паузе")
                                    .font(.caption.monospacedDigit()).foregroundColor(mint)
                            }
                        }
                        if !vm.lastTest.isEmpty { Text(vm.lastTest).font(.caption) }
                    }
                    Spacer()
                    if !vm.transcript.isEmpty {
                        Button {
                            UIPasteboard.general.string = vm.transcript
                        } label: {
                            Image(systemName: "doc.on.doc")
                                .font(.system(size: 15, weight: .semibold))
                                .foregroundColor(mint)
                                .padding(9)
                                .background(surface)
                                .clipShape(Circle())
                        }
                    }
                }

                VStack(spacing: 8) {
                    HStack(spacing: 8) {
                        ForEach(GigaModelVariant.allCases) { v in
                            Button {
                                guard vm.selectedVariant != v else { return }
                                vm.selectedVariant = v
                                vm.reloadModel()
                            } label: {
                                Text(v.shortTitle)
                                    .font(.system(size: 13, weight: .semibold))
                                    .frame(maxWidth: .infinity)
                                    .padding(.vertical, 8)
                                    .background(vm.selectedVariant == v ? violet.opacity(0.25) : raised)
                                    .foregroundColor(vm.selectedVariant == v ? violet : .white.opacity(0.75))
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 10)
                                            .stroke(vm.selectedVariant == v ? violet.opacity(0.7) : .clear, lineWidth: 1)
                                    )
                                    .clipShape(RoundedRectangle(cornerRadius: 10))
                            }
                            .disabled(vm.isRecording || vm.isLoadingModel || vm.isBenchmarking)
                        }

                        Menu {
                            ForEach(GigaComputeMode.allCases) { c in
                                Button(c.title) {
                                    vm.selectedCompute = c
                                    vm.reloadModel()
                                }
                            }
                            Divider()
                            Toggle("Порог тишины −50 дБ", isOn: $vm.useVoiceGate)
                            Toggle("Замена IT-терминов", isOn: $vm.applyTerms)
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: "cpu")
                                Text(vm.selectedCompute == .ane ? "Авто" : "GPU")
                            }
                            .font(.system(size: 13, weight: .semibold))
                            .padding(.horizontal, 12)
                            .padding(.vertical, 8)
                            .background(raised)
                            .foregroundColor(mint)
                            .clipShape(RoundedRectangle(cornerRadius: 10))
                        }
                        .disabled(vm.isRecording || vm.isLoadingModel || vm.isBenchmarking)
                    }

                    HStack(spacing: 8) {
                        metricBadge(
                            label: "Загрузка",
                            value: vm.loadSec.map { String(format: "%.2f с", $0) } ?? "—"
                        )
                        metricBadge(
                            label: "Шаг 640 мс",
                            value: vm.lastStepMs.map { String(format: "%.0f мс (%.0f×)", $0, 640.0 / max($0, 1)) } ?? "—"
                        )
                        metricBadge(
                            label: "Память",
                            value: String(format: "%.0f МБ", vm.memoryMB)
                        )
                        metricBadge(
                            label: "Нагрев",
                            value: vm.thermalText
                        )
                    }
                }
                .padding(10)
                .background(surface)
                .clipShape(RoundedRectangle(cornerRadius: 14))

                ScrollView {
                    VStack(alignment: .leading, spacing: 8) {
                        if vm.transcript.isEmpty {
                            Text(vm.isRecording
                                 ? "Говорите по-русски (в том числе с английскими IT-словами)…"
                                 : "Нажмите кнопку микрофона внизу, чтобы проверить потоковый GigaAM v4 (640 мс) прямо на этом iPhone без участия Мака.")
                                .font(.system(size: 17))
                                .foregroundColor(.white.opacity(0.38))
                                .frame(maxWidth: .infinity, alignment: .leading)
                        } else {
                            Text(vm.transcript)
                                .font(.system(size: 19, weight: .regular))
                                .foregroundColor(.white)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .textSelection(.enabled)
                        }
                    }
                    .padding(16)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(surface)
                .clipShape(RoundedRectangle(cornerRadius: 16))

                HStack(spacing: 16) {
                    if vm.isRecording {
                        VStack(alignment: .leading, spacing: 3) {
                            Text(String(format: "%02d:%02d", Int(vm.recordingSeconds) / 60, Int(vm.recordingSeconds) % 60))
                                .font(.system(size: 16, weight: .bold, design: .monospaced))
                                .foregroundColor(pink)
                            GeometryReader { geo in
                                let norm = max(0.04, min(1.0, (vm.levelDB + 65.0) / 45.0))
                                ZStack(alignment: .leading) {
                                    Capsule().fill(raised)
                                    Capsule().fill(vm.levelDB >= -50.0 ? mint : Color.white.opacity(0.25))
                                        .frame(width: geo.size.width * norm)
                                }
                            }
                            .frame(height: 8)
                        }
                    } else {
                        VStack(alignment: .leading, spacing: 2) {
                            Text("Потоковый GigaAM v4 RNNT")
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundColor(.white.opacity(0.85))
                            Text(vm.stopToFinalMs.map { String(format: "От Stop до финала: %.0f мс", $0) } ?? "Контекст 640 мс · локально")
                                .font(.system(size: 12))
                                .foregroundColor(.white.opacity(0.5))
                        }
                        Spacer()
                    }

                    Button {
                        vm.toggleRecording()
                    } label: {
                        HStack(spacing: 8) {
                            Image(systemName: vm.isRecording ? "stop.fill" : "mic.fill")
                                .font(.system(size: 18, weight: .bold))
                            Text(vm.isRecording ? "Стоп" : "Диктовать")
                                .font(.system(size: 16, weight: .bold))
                        }
                        .foregroundColor(vm.isRecording ? .white : .black)
                        .padding(.horizontal, 22)
                        .padding(.vertical, 14)
                        .background(vm.isRecording ? pink : mint)
                        .clipShape(Capsule())
                    }
                    .disabled(vm.isLoadingModel || vm.isBenchmarking)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)
                .background(surface)
                .clipShape(RoundedRectangle(cornerRadius: 18))
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
        }
    }

    private func metricBadge(label: String, value: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(label)
                .font(.system(size: 10, weight: .medium))
                .foregroundColor(.white.opacity(0.5))
            Text(value)
                .font(.system(size: 12, weight: .semibold, design: .monospaced))
                .foregroundColor(.white)
                .lineLimit(1)
                .minimumScaleFactor(0.75)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 8)
        .padding(.vertical, 6)
        .background(raised)
        .clipShape(RoundedRectangle(cornerRadius: 8))
    }
}
