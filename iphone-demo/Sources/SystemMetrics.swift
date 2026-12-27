import Darwin
import Foundation
import UIKit

struct DeviceSnapshot: Codable {
    let timestampSec: Double
    let memoryMB: Double
    let cpuPercent: Double
    let thermalState: String
    let thermalRaw: Int
    let batteryLevel: Float
    let batteryState: String
}

enum SystemMetrics {
    static func memoryFootprintMB() -> Double { memoryInfo().phys_footprint.mib }

    static func memoryInfo() -> task_vm_info_data_t {
        var info = task_vm_info_data_t()
        var count = mach_msg_type_number_t(MemoryLayout<task_vm_info_data_t>.size / MemoryLayout<natural_t>.size)
        let kr = withUnsafeMutablePointer(to: &info) {
            $0.withMemoryRebound(to: integer_t.self, capacity: Int(count)) {
                task_info(mach_task_self_, task_flavor_t(TASK_VM_INFO), $0, &count)
            }
        }
        return kr == KERN_SUCCESS ? info : task_vm_info_data_t()
    }

    static func cpuUsagePercent() -> Double {
        var threadList: thread_act_array_t?
        var threadCount: mach_msg_type_number_t = 0
        guard task_threads(mach_task_self_, &threadList, &threadCount) == KERN_SUCCESS,
              let list = threadList else { return 0 }
        defer {
            let size = vm_size_t(Int(threadCount) * MemoryLayout<thread_t>.stride)
            vm_deallocate(mach_task_self_, vm_address_t(bitPattern: list), size)
        }
        var total = 0.0
        for i in 0..<Int(threadCount) {
            var info = thread_basic_info()
            var count = mach_msg_type_number_t(THREAD_INFO_MAX)
            let kr = withUnsafeMutablePointer(to: &info) {
                $0.withMemoryRebound(to: integer_t.self, capacity: Int(count)) {
                    thread_info(list[i], thread_flavor_t(THREAD_BASIC_INFO), $0, &count)
                }
            }
            if kr == KERN_SUCCESS && (info.flags & TH_FLAGS_IDLE) == 0 {
                total += Double(info.cpu_usage) / Double(TH_USAGE_SCALE) * 100.0
            }
        }
        return total
    }

    static func thermalName(_ state: ProcessInfo.ThermalState) -> String {
        switch state {
        case .nominal: return "nominal"
        case .fair: return "fair"
        case .serious: return "serious"
        case .critical: return "critical"
        @unknown default: return "unknown"
        }
    }

    static func thermalRussian(_ state: ProcessInfo.ThermalState) -> String {
        switch state {
        case .nominal: return "Норма"
        case .fair: return "Тёплый"
        case .serious: return "Горячий"
        case .critical: return "Перегрев"
        @unknown default: return "?"
        }
    }

    static func batteryStateName(_ state: UIDevice.BatteryState) -> String {
        switch state {
        case .unplugged: return "unplugged"
        case .charging: return "charging"
        case .full: return "full"
        case .unknown: return "unknown"
        @unknown default: return "unknown"
        }
    }

    @MainActor static func snapshot(since start: TimeInterval = 0) -> DeviceSnapshot {
        let th = ProcessInfo.processInfo.thermalState
        let dev = UIDevice.current
        if !dev.isBatteryMonitoringEnabled {
            dev.isBatteryMonitoringEnabled = true
        }
        return DeviceSnapshot(
            timestampSec: ProcessInfo.processInfo.systemUptime - start,
            memoryMB: memoryFootprintMB(),
            cpuPercent: cpuUsagePercent(),
            thermalState: thermalName(th),
            thermalRaw: th.rawValue,
            batteryLevel: dev.batteryLevel,
            batteryState: batteryStateName(dev.batteryState)
        )
    }
}

extension BinaryInteger {
    var mib: Double { Double(self) / 1048576 }
}
