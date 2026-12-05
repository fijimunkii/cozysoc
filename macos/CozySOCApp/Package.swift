// swift-tools-version:6.0
// The Cozy SOC menu-bar app (ADR 0012 §1). scripts/make-macos-menu-app.sh
// builds the executable and assembles Cozy SOC.app around a cozysoc binary.
import PackageDescription

let package = Package(
    name: "CozySOCApp",
    platforms: [.macOS(.v13)],
    targets: [
        // Decisions that do not touch AppKit, ServiceManagement or processes,
        // behind protocols so they are unit-tested with fakes.
        .target(name: "CozySOCCore"),
        // AppKit menu, SMAppService, launchctl and child-process adapters.
        .executableTarget(name: "CozySOCApp", dependencies: ["CozySOCCore"]),
        .testTarget(name: "CozySOCCoreTests", dependencies: ["CozySOCCore"]),
    ]
)
