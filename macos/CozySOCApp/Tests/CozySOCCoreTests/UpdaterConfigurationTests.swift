import CozySOCCore
import XCTest

final class UpdaterConfigurationTests: XCTestCase {
    /// 32 bytes, base64, as generate_keys prints a public key. Not a real key.
    let sampleKey = Data(repeating: 7, count: 32).base64EncodedString()

    func releaseInfo(_ changes: [String: Any?] = [:]) -> [String: Any] {
        var info: [String: Any] = [
            "CFBundleShortVersionString": "0.2.0",
            "CFBundleVersion": "14",
            "SUFeedURL": "https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k1.xml",
            "SUPublicEDKey": sampleKey,
            "SURequireSignedFeed": true,
            "SUVerifyUpdateBeforeExtraction": true,
            "SUEnableSystemProfiling": false,
            "SUPromptUserOnFirstLaunch": true,
        ]
        for (key, value) in changes {
            info[key] = value
        }
        return info
    }

    func testAReleaseWithAKeyAndTheRequiredSettingsStartsTheUpdater() {
        XCTAssertEqual(updaterAvailability(infoDictionary: releaseInfo()), .available)
    }

    func testDeveloperBuildsNeverUpdateThemselves() {
        for (short, build) in [("0.0.0", "0"), ("dev", "dev")] {
            let info = releaseInfo(["CFBundleShortVersionString": short, "CFBundleVersion": build])
            XCTAssertEqual(updaterAvailability(infoDictionary: info), .unavailable("Updates are off in developer builds."))
        }
        XCTAssertNotEqual(updaterAvailability(infoDictionary: nil), .available)
    }

    func testThePlaceholderOrAMalformedKeyKeepsTheUpdaterOff() {
        for key: Any? in [UpdateSettings.publicKeyPlaceholder, nil, "", "AAAA", Data(count: 31).base64EncodedString(),
                          Data(count: 64).base64EncodedString(), 42] {
            XCTAssertEqual(updaterAvailability(infoDictionary: releaseInfo(["SUPublicEDKey": key])),
                           .unavailable("This build has no update key."), "\(String(describing: key))")
        }
    }

    func testOnlyTheFixedPerKeyFeedIsAccepted() {
        for feed: Any? in [nil, "http://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k1.xml",
                           "https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast.xml",
                           "https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k0.xml",
                           "https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k01.xml",
                           "https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k1.xml?x=1",
                           "https://example.com/appcast-k1.xml"] {
            XCTAssertEqual(updaterAvailability(infoDictionary: releaseInfo(["SUFeedURL": feed])),
                           .unavailable("This build has no valid update feed."), "\(String(describing: feed))")
        }
        XCTAssertEqual(UpdateSettings.keyGeneration(feedURL: "https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k1.xml"), 1)
        XCTAssertEqual(UpdateSettings.keyGeneration(feedURL: "https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k12.xml"), 12)
    }

    func testAWeakenedSettingKeepsTheUpdaterOff() {
        let weakened: [[String: Any?]] = [
            ["SURequireSignedFeed": false], ["SURequireSignedFeed": nil],
            ["SUVerifyUpdateBeforeExtraction": false], ["SUVerifyUpdateBeforeExtraction": nil],
            ["SUEnableSystemProfiling": true], ["SUEnableSystemProfiling": nil],
            ["SUPromptUserOnFirstLaunch": false],
            // Automatic checks must wait for the person's answer.
            ["SUEnableAutomaticChecks": true], ["SUEnableAutomaticChecks": false],
        ]
        for change in weakened {
            XCTAssertEqual(updaterAvailability(infoDictionary: releaseInfo(change)),
                           .unavailable("This build's update settings are not the release settings."), "\(change)")
        }
    }
}
