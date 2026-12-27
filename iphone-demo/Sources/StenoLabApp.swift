import SwiftUI
import UIKit

@main
struct StenoLabApp: App {
    @StateObject private var vm = StenoLabViewModel()

    init() {
        UIDevice.current.isBatteryMonitoringEnabled = true
    }

    var body: some Scene {
        WindowGroup {
            ContentView(vm: vm)
                .preferredColorScheme(.dark)
                .onAppear {
                    UIApplication.shared.isIdleTimerDisabled = true
                    vm.onAppear()
                }
        }
    }
}
