// swift-tools-version:6.0
// The Cozy SOC menu-bar app (ADR 0012 §1). scripts/make-macos-app.sh, run by
// scripts/build-dev-bundle.sh, builds the executable and assembles Cozy SOC.app
// around a cozysoc binary.
import PackageDescription

let package = Package(
    name: "CozySOCApp",
    platforms: [.macOS(.v13)],
    dependencies: [
        // The updater (ADR 0012 §4), pinned to one stable release. Its version
        // and checksum are recorded in Package.resolved, and the bundle's SBOM
        // and notices name it. Changing it means updating
        // scripts/make-macos-app.sh's expected Sparkle version too.
        .package(url: "https://github.com/sparkle-project/Sparkle", exact: "2.10.1"),
    ],
    targets: [
        // Decisions that do not touch AppKit, ServiceManagement, Sparkle or
        // processes, behind protocols so they are unit-tested with fakes.
        .target(name: "CozySOCCore"),
        // AppKit menu, Sparkle, SMAppService, launchctl and child-process
        // adapters.
        .executableTarget(
            name: "CozySOCApp",
            dependencies: ["CozySOCCore", .product(name: "Sparkle", package: "Sparkle")],
            // Cozy SOC.app embeds Sparkle.framework in Contents/Frameworks,
            // beside Contents/MacOS where this executable runs.
            linkerSettings: [.unsafeFlags(["-Xlinker", "-rpath", "-Xlinker", "@executable_path/../Frameworks"])]
        ),
        .testTarget(name: "CozySOCCoreTests", dependencies: ["CozySOCCore"]),
    ]
)
