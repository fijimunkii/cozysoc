import CozySOCCore
import XCTest

/// Pins the checked-in plists the assembly script copies into the app.
final class BundlePlistTests: XCTestCase {
    private func plist(_ relative: String) throws -> [String: Any] {
        let packageRoot = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        let data = try Data(contentsOf: packageRoot.appendingPathComponent(relative))
        return try XCTUnwrap(PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any])
    }

    func testLaunchAgentPlist() throws {
        let agent = try plist("Bundle/LaunchAgents/\(ServiceIdentity.plistName)")
        XCTAssertEqual(agent["Label"] as? String, ServiceIdentity.label)
        XCTAssertEqual(agent["BundleProgram"] as? String, "Contents/MacOS/cozysoc")
        // INTEGRATION POINT: "--launchd" is the launchd-mode flag the
        // controller branch adds; serve takes no per-user arguments.
        XCTAssertEqual(agent["ProgramArguments"] as? [String], ["cozysoc", "serve", "--launchd"])
        XCTAssertEqual(agent["AssociatedBundleIdentifiers"] as? [String], [ServiceIdentity.bundleIdentifier])
        XCTAssertEqual(agent["RunAtLoad"] as? Bool, true)
        XCTAssertEqual(agent["KeepAlive"] as? Bool, true)
        XCTAssertEqual(agent["ThrottleInterval"] as? Int, 10)
        XCTAssertEqual(agent["Umask"] as? Int, 0o77)
        XCTAssertEqual(agent["StandardOutPath"] as? String, "/dev/null")
        XCTAssertEqual(agent["StandardErrorPath"] as? String, "/dev/null")
        XCTAssertEqual(Set(agent.keys), ["Label", "BundleProgram", "ProgramArguments", "AssociatedBundleIdentifiers", "RunAtLoad", "KeepAlive", "ThrottleInterval", "Umask", "StandardOutPath", "StandardErrorPath"])
    }

    func testAppInfoPlist() throws {
        let info = try plist("Bundle/Info.plist")
        XCTAssertEqual(info["CFBundleIdentifier"] as? String, ServiceIdentity.bundleIdentifier)
        XCTAssertEqual(info["CFBundleExecutable"] as? String, "Cozy SOC")
        XCTAssertEqual(info["LSUIElement"] as? Bool, true)
        XCTAssertEqual(info["LSMinimumSystemVersion"] as? String, "13.0")
        XCTAssertNotNil(info["NSLocalNetworkUsageDescription"])
        // Developer builds carry no version; see checkVersions.
        XCTAssertTrue(AppVersion(infoDictionary: info).isDeveloperBuild)
    }
}
