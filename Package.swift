// swift-tools-version: 6.0
// The Swift client of steno (swift/README.md). It's at the root so that apps can add the repo itself.
import PackageDescription

let package = Package(
    name: "Steno",
    platforms: [.iOS(.v17), .macOS(.v14)],
    products: [.library(name: "Steno", targets: ["Steno"])],
    targets: [
        .target(name: "Steno", path: "swift/Sources/Steno"),
        .testTarget(name: "StenoTests", dependencies: ["Steno"], path: "swift/Tests/StenoTests"),
    ]
)
