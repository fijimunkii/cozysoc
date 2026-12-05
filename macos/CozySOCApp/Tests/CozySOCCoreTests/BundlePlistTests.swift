import CozySOCCore
import XCTest

/// Pins the checked-in plists scripts/make-macos-app.sh puts in the app.
final class BundlePlistTests: XCTestCase {
    private let packageRoot = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()

    private func parse(_ data: Data) throws -> [String: Any] {
        try XCTUnwrap(PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any])
    }

    private func plist(_ relative: String) throws -> [String: Any] {
        try parse(Data(contentsOf: packageRoot.appendingPathComponent(relative)))
    }

    /// The app's one Info.plist source, shared with the controller's install
    /// check, rendered as the script renders it.
    private func renderedInfoPlist(version: String, build: String) throws -> [String: Any] {
        let template = try String(contentsOf: packageRoot.appendingPathComponent("../../cmd/cozysoc/macos/Info.plist.template").standardizedFileURL, encoding: .utf8)
        for placeholder in ["@COZYSOC_VERSION@", "@COZYSOC_BUILD_NUMBER@"] {
            XCTAssertEqual(template.components(separatedBy: placeholder).count, 2, placeholder)
        }
        let rendered = template
            .replacingOccurrences(of: "@COZYSOC_VERSION@", with: version)
            .replacingOccurrences(of: "@COZYSOC_BUILD_NUMBER@", with: build)
        return try parse(Data(rendered.utf8))
    }

    func testLaunchAgentPlist() throws {
        let agent = try plist("Bundle/LaunchAgents/\(ServiceIdentity.plistName)")
        XCTAssertEqual(agent["Label"] as? String, ServiceIdentity.label)
        XCTAssertEqual(agent["BundleProgram"] as? String, "Contents/MacOS/cozysoc")
        // `serve --launchd` uses the default state and log paths and the
        // stored check opt-ins, so the plist names no per-user arguments.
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
        let info = try renderedInfoPlist(version: "0.0.0", build: "0")
        XCTAssertEqual(info["CFBundleIdentifier"] as? String, ServiceIdentity.bundleIdentifier)
        XCTAssertEqual(info["CFBundleExecutable"] as? String, "Cozy SOC")
        XCTAssertEqual(info["LSUIElement"] as? Bool, true)
        XCTAssertEqual(info["LSMinimumSystemVersion"] as? String, "13.0")
        XCTAssertNotNil(info["NSLocalNetworkUsageDescription"])
        // An unstamped bundle is a developer build; see checkVersions.
        XCTAssertTrue(AppVersion(infoDictionary: info).isDeveloperBuild)
        let stamped = try renderedInfoPlist(version: "0.1.0", build: "1")
        XCTAssertEqual(AppVersion(infoDictionary: stamped), AppVersion(shortVersion: "0.1.0", build: "1"))
        XCTAssertTrue(checkVersions(app: AppVersion(infoDictionary: stamped), controllerOutput: "cozysoc 0.1.0 (build 1)\n").allowsRegistration)
    }
}
