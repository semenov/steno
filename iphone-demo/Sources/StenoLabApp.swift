import SwiftUI
import UIKit

@main
struct StenoLabApp: App {
    @StateObject private var vm = StenoLabViewModel()

    init() {
        LabClock.start = LabClock.now
        UIDevice.current.isBatteryMonitoringEnabled = true
    }

    var body: some Scene {
        WindowGroup {
            ContentView(vm: vm)
                .preferredColorScheme(.dark)
                .onAppear {
                    UIApplication.shared.isIdleTimerDisabled = vm.isBenchmarking || vm.isRecording
                    vm.onAppear()
                }
                .onChange(of: vm.isBenchmarking || vm.isRecording) { _, active in
                    UIApplication.shared.isIdleTimerDisabled = active
                }
        }
    }
}
