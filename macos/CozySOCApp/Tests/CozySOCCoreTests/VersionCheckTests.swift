import CozySOCCore
import XCTest

final class VersionCheckTests: XCTestCase {
    let developerApp = AppVersion(shortVersion: nil, build: nil)
    let releaseApp = AppVersion(shortVersion: "0.2.0", build: "14")

    func testTodaysDeveloperOutputParses() {
        XCTAssertEqual(ControllerVersion.parse(developerVersionOutput), ControllerVersion(version: "dev", build: nil))
    }

    func testBuildNumberFormats() {
        XCTAssertEqual(ControllerVersion.parse("cozysoc 0.2.0 (14)\n"), ControllerVersion(version: "0.2.0", build: "14"))
        XCTAssertEqual(ControllerVersion.parse("cozysoc v0.2.0 (build 14)\n"), ControllerVersion(version: "v0.2.0", build: "14"))
        XCTAssertEqual(ControllerVersion.parse("cozysoc 0.2.0\nBuild number: 14\nBuild channel: release\n"), ControllerVersion(version: "0.2.0", build: "14"))
        XCTAssertEqual(ControllerVersion.parse("cozysoc 0.2.0\nBuild: 14\n"), ControllerVersion(version: "0.2.0", build: "14"))
    }

    func testMalformedOutputDoesNotParse() {
        for output in ["", "\n", "cozysoc", "other 0.2.0", "cozysoc 0.2.0 extra", "cozysoc 0.2.0 (abc)", "cozysoc 0.2.0 (14)\nBuild: 15", "cozysoc 0.2.0;rm"] {
            XCTAssertNil(ControllerVersion.parse(output), output)
        }
    }

    func testDeveloperAppAndDeveloperControllerMatch() {
        XCTAssertTrue(checkVersions(app: developerApp, controllerOutput: developerVersionOutput).allowsRegistration)
        // A key set to "dev" counts as unset.
        XCTAssertTrue(checkVersions(app: AppVersion(shortVersion: "dev", build: ""), controllerOutput: developerVersionOutput).allowsRegistration)
    }

    func testDeveloperOnOneSideOnlyIsAMismatch() {
        XCTAssertFalse(checkVersions(app: developerApp, controllerOutput: "cozysoc 0.2.0 (14)").allowsRegistration)
        // A binary built with VCS stamping reports a Go pseudo-version.
        XCTAssertFalse(checkVersions(app: developerApp, controllerOutput: "cozysoc v0.0.0-20261204120000-851cd2b0a1b2+dirty").allowsRegistration)
        XCTAssertFalse(checkVersions(app: releaseApp, controllerOutput: developerVersionOutput).allowsRegistration)
    }

    func testReleaseVersionsMustMatchExactly() {
        XCTAssertTrue(checkVersions(app: releaseApp, controllerOutput: "cozysoc 0.2.0 (14)").allowsRegistration)
        XCTAssertTrue(checkVersions(app: releaseApp, controllerOutput: "cozysoc v0.2.0\nBuild number: 14").allowsRegistration)
        XCTAssertFalse(checkVersions(app: releaseApp, controllerOutput: "cozysoc 0.2.1 (14)").allowsRegistration)
        XCTAssertFalse(checkVersions(app: releaseApp, controllerOutput: "cozysoc 0.2.0 (13)").allowsRegistration)
        XCTAssertFalse(checkVersions(app: releaseApp, controllerOutput: "cozysoc 0.2.0").allowsRegistration, "no build number to compare")
        XCTAssertFalse(checkVersions(app: AppVersion(shortVersion: "0.2.0", build: nil), controllerOutput: "cozysoc 0.2.0 (14)").allowsRegistration)
        XCTAssertFalse(checkVersions(app: releaseApp, controllerOutput: "garbage").allowsRegistration)
    }

    func testOneKeySetToDevIsReportedAsSuch() {
        for app in [AppVersion(shortVersion: "dev", build: "14"), AppVersion(shortVersion: "0.2.0", build: "dev")] {
            for output in [developerVersionOutput, "cozysoc 0.2.0 (14)"] {
                guard case .mismatch(let reason) = checkVersions(app: app, controllerOutput: output) else {
                    return XCTFail("\(app) matched \(output)")
                }
                XCTAssertTrue(reason.contains("only one of"), reason)
                XCTAssertTrue(reason.contains("\"dev\""), reason)
                XCTAssertFalse(reason.contains("?"), reason)
            }
        }
    }

    func testTheControllerBranchFormatMatches() {
        // `cozysoc version` with -ldflags stamping prints "(build N)".
        let output = "cozysoc 0.2.0 (build 14)\nBuild channel: developer. This is an unsigned developer build, not a signed or supported release.\n"
        XCTAssertTrue(checkVersions(app: releaseApp, controllerOutput: output).allowsRegistration)
    }

    func testUnstampedBundleIsADeveloperBuild() {
        // An unstamped bundle renders 0.0.0 and 0; its controller prints "dev".
        let unstamped = AppVersion(shortVersion: "0.0.0", build: "0")
        XCTAssertTrue(unstamped.isDeveloperBuild)
        XCTAssertTrue(checkVersions(app: unstamped, controllerOutput: developerVersionOutput).allowsRegistration)
        XCTAssertFalse(checkVersions(app: unstamped, controllerOutput: "cozysoc 0.1.0 (build 1)").allowsRegistration)
        // Only the pair is unstamped.
        XCTAssertEqual(AppVersion(shortVersion: "0.0.0", build: "3"), AppVersion(shortVersion: "0.0.0", build: "3"))
        XCTAssertFalse(AppVersion(shortVersion: "0.0.0", build: "3").isDeveloperBuild)
        XCTAssertTrue(checkVersions(app: AppVersion(shortVersion: "0.0.0", build: "3"), controllerOutput: "cozysoc 0.0.0 (build 3)").allowsRegistration)
        XCTAssertFalse(checkVersions(app: AppVersion(shortVersion: "0.1.0", build: "0"), controllerOutput: developerVersionOutput).allowsRegistration)
    }

    func testAppVersionFromInfoDictionary() {
        XCTAssertEqual(AppVersion(infoDictionary: ["CFBundleShortVersionString": "0.2.0", "CFBundleVersion": "14"]), releaseApp)
        XCTAssertTrue(AppVersion(infoDictionary: ["CFBundleIdentifier": "com.cozysoc.controller"]).isDeveloperBuild)
        XCTAssertTrue(AppVersion(infoDictionary: nil).isDeveloperBuild)
    }
}
