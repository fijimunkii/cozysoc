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

    /// One of the Info.plist templates the controller's install check also
    /// embeds, rendered as the script renders it.
    private func renderedInfoPlist(_ name: String, version: String, build: String) throws -> [String: Any] {
        let template = try String(contentsOf: packageRoot.appendingPathComponent("../../cmd/cozysoc/macos/\(name)").standardizedFileURL, encoding: .utf8)
        for placeholder in ["@COZYSOC_VERSION@", "@COZYSOC_BUILD_NUMBER@"] {
            XCTAssertEqual(template.components(separatedBy: placeholder).count, 2, placeholder)
        }
        let rendered = template
            .replacingOccurrences(of: "@COZYSOC_VERSION@", with: version)
            .replacingOccurrences(of: "@COZYSOC_BUILD_NUMBER@", with: build)
        return try parse(Data(rendered.utf8))
    }

    private func appInfoPlist(version: String = "0.0.0", build: String = "0") throws -> [String: Any] {
        try renderedInfoPlist("App-Info.plist.template", version: version, build: build)
    }

    private func controllerInfoPlist(version: String = "0.0.0", build: String = "0") throws -> [String: Any] {
        try renderedInfoPlist("Controller-Info.plist.template", version: version, build: build)
    }

    func testLaunchAgentPlist() throws {
        let agent = try plist("Bundle/LaunchAgents/\(ServiceIdentity.plistName)")
        XCTAssertEqual(agent["Label"] as? String, ServiceIdentity.label)
        // The controller app's main executable, not an extra executable of
        // the menu app: macOS attributes Local Network access to the app whose
        // main executable runs.
        XCTAssertEqual(agent["BundleProgram"] as? String, "Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc")
        XCTAssertEqual(agent["BundleProgram"] as? String, ServiceIdentity.controllerExecutablePath)
        // `serve --launchd` uses the default state and log paths and the
        // stored check opt-ins, so the plist names no per-user arguments.
        XCTAssertEqual(agent["ProgramArguments"] as? [String], ["cozysoc", "serve", "--launchd"])
        // The controller app's identity, the one that holds the Local Network
        // grant, as the developer install writes it.
        XCTAssertEqual(agent["AssociatedBundleIdentifiers"] as? [String], [ServiceIdentity.bundleIdentifier])
        XCTAssertEqual(agent["RunAtLoad"] as? Bool, true)
        XCTAssertEqual(agent["KeepAlive"] as? Bool, true)
        XCTAssertEqual(agent["ThrottleInterval"] as? Int, 10)
        XCTAssertEqual(agent["Umask"] as? Int, 0o77)
        XCTAssertEqual(agent["StandardOutPath"] as? String, "/dev/null")
        XCTAssertEqual(agent["StandardErrorPath"] as? String, "/dev/null")
        XCTAssertEqual(Set(agent.keys), ["Label", "BundleProgram", "ProgramArguments", "AssociatedBundleIdentifiers", "RunAtLoad", "KeepAlive", "ThrottleInterval", "Umask", "StandardOutPath", "StandardErrorPath"])
    }

    func testControllerAppInfoPlist() throws {
        let info = try controllerInfoPlist()
        XCTAssertEqual(info["CFBundleIdentifier"] as? String, ServiceIdentity.bundleIdentifier)
        XCTAssertEqual(info["CFBundleExecutable"] as? String, "cozysoc")
        XCTAssertEqual(info["CFBundlePackageType"] as? String, "APPL")
        XCTAssertEqual(info["CFBundleDisplayName"] as? String, "Cozy SOC")
        XCTAssertEqual(info["LSUIElement"] as? Bool, true)
        XCTAssertEqual(info["LSMinimumSystemVersion"] as? String, "13.0")
        XCTAssertNotNil(info["NSLocalNetworkUsageDescription"])
        XCTAssertTrue(AppVersion(infoDictionary: info).isDeveloperBuild)
        XCTAssertEqual(AppVersion(infoDictionary: try controllerInfoPlist(version: "0.1.0", build: "1")), AppVersion(shortVersion: "0.1.0", build: "1"))
    }

    func testMenuAppInfoPlist() throws {
        let info = try appInfoPlist()
        XCTAssertEqual(info["CFBundleIdentifier"] as? String, ServiceIdentity.appBundleIdentifier)
        XCTAssertNotEqual(ServiceIdentity.appBundleIdentifier, ServiceIdentity.bundleIdentifier)
        XCTAssertEqual(info["CFBundleExecutable"] as? String, "Cozy SOC")
        XCTAssertEqual(info["CFBundlePackageType"] as? String, "APPL")
        XCTAssertEqual(info["LSUIElement"] as? Bool, true)
        XCTAssertEqual(info["LSMinimumSystemVersion"] as? String, "13.0")
        // An unstamped bundle is a developer build; see checkVersions.
        XCTAssertTrue(AppVersion(infoDictionary: info).isDeveloperBuild)
        let stamped = try appInfoPlist(version: "0.1.0", build: "1")
        XCTAssertEqual(AppVersion(infoDictionary: stamped), AppVersion(shortVersion: "0.1.0", build: "1"))
        XCTAssertTrue(checkVersions(app: AppVersion(infoDictionary: stamped), controllerOutput: "cozysoc 0.1.0 (build 1)\n").allowsRegistration)
    }

    func testTheTwoAppsDifferOnlyInIdentityExecutableIconAndUpdates() throws {
        var app = try appInfoPlist(version: "0.1.0", build: "1")
        var controller = try controllerInfoPlist(version: "0.1.0", build: "1")
        // Only the outer app, which people see in Finder, Login Items and
        // dialogs, has an icon.
        XCTAssertEqual(app["CFBundleIconFile"] as? String, "AppIcon")
        XCTAssertNil(controller["CFBundleIconFile"])
        app["CFBundleIconFile"] = nil
        for key in ["CFBundleIdentifier", "CFBundleExecutable"] {
            XCTAssertNotEqual(app[key] as? String, controller[key] as? String, key)
            app[key] = nil
            controller[key] = nil
        }
        // Only the outer app updates; the controller app has no Sparkle keys.
        XCTAssertEqual(controller.keys.filter { $0.hasPrefix("SU") }, [])
        for key in app.keys where key.hasPrefix("SU") {
            app[key] = nil
        }
        XCTAssertEqual(NSDictionary(dictionary: app), NSDictionary(dictionary: controller))
    }

    /// scripts/make-macos-app.sh copies the checked-in icon that
    /// CFBundleIconFile names into Contents/Resources.
    func testMenuAppIconIsCheckedIn() throws {
        let icon = try Data(contentsOf: packageRoot.appendingPathComponent("Bundle/Resources/AppIcon.icns"))
        XCTAssertEqual(icon.prefix(4), Data("icns".utf8))
        XCTAssertEqual(Int(icon[4]) << 24 | Int(icon[5]) << 16 | Int(icon[6]) << 8 | Int(icon[7]), icon.count, "the icns header length matches the file")
    }

    /// ADR 0012 §4: a signed feed at the fixed per-key URL, verification before
    /// extraction, no system profiling, and automatic checks off until the
    /// person agrees on first launch. scripts/release-macos.sh and the
    /// controller's byte-exact install check use the same template.
    func testMenuAppUpdateSettings() throws {
        let info = try appInfoPlist(version: "0.1.0", build: "1")
        let feed = try XCTUnwrap(info["SUFeedURL"] as? String)
        XCTAssertEqual(feed, "https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k1.xml")
        XCTAssertEqual(UpdateSettings.keyGeneration(feedURL: feed), 1)
        let key = try XCTUnwrap(info["SUPublicEDKey"] as? String)
        XCTAssertTrue(key == UpdateSettings.publicKeyPlaceholder || UpdateSettings.isPublicKey(key), key)
        XCTAssertEqual(info["SURequireSignedFeed"] as? Bool, true)
        XCTAssertEqual(info["SUVerifyUpdateBeforeExtraction"] as? Bool, true)
        XCTAssertEqual(info["SUEnableSystemProfiling"] as? Bool, false)
        XCTAssertEqual(info["SUPromptUserOnFirstLaunch"] as? Bool, true)
        XCTAssertNil(info["SUEnableAutomaticChecks"])
        XCTAssertEqual(Set(info.keys.filter { $0.hasPrefix("SU") }), [
            "SUFeedURL", "SUPublicEDKey", "SURequireSignedFeed", "SUVerifyUpdateBeforeExtraction",
            "SUEnableSystemProfiling", "SUPromptUserOnFirstLaunch",
        ])
        // The settings are what the app requires before it starts Sparkle; only
        // the key decides, and a developer build never starts it.
        let expected: UpdaterAvailability = key == UpdateSettings.publicKeyPlaceholder
            ? .unavailable("This build has no update key.") : .available
        XCTAssertEqual(updaterAvailability(infoDictionary: info), expected)
        XCTAssertEqual(updaterAvailability(infoDictionary: try appInfoPlist()), .unavailable("Updates are off in developer builds."))
    }
}
