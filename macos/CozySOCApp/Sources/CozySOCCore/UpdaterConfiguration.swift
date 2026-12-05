import Foundation

/// The Sparkle settings Cozy SOC.app's Info.plist carries (ADR 0012 §4), and
/// whether this build may start the updater.
///
/// The settings come from cmd/cozysoc/macos/App-Info.plist.template, which is
/// the one place that names the update key and its feed. Each EdDSA key has a
/// generation, `kN`, and its own appcast, so `SUFeedURL` and `SUPublicEDKey`
/// change together when the key is rotated (ADR 0012 §5).
public enum UpdateSettings {
    /// What `SUPublicEDKey` holds until the maintainer generates the key. The
    /// app does not start the updater with it, and the release script refuses
    /// to build a release while it is there.
    public static let publicKeyPlaceholder = "COZYSOC_SPARKLE_PUBLIC_ED_KEY_PLACEHOLDER"
    public static let feedURLPrefix = "https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k"
    public static let feedURLSuffix = ".xml"

    /// The key generation in a feed URL of the fixed shape
    /// `…/releases/latest/download/appcast-kN.xml`, or nil for any other URL.
    public static func keyGeneration(feedURL: String) -> Int? {
        guard feedURL.hasPrefix(feedURLPrefix), feedURL.hasSuffix(feedURLSuffix) else {
            return nil
        }
        let digits = feedURL.dropFirst(feedURLPrefix.count).dropLast(feedURLSuffix.count)
        guard (1...3).contains(digits.count), digits.first != "0", digits.allSatisfy({ ("0"..."9").contains($0) }) else {
            return nil
        }
        return Int(digits)
    }

    /// True for a base64 Ed25519 public key as `generate_keys` prints it: 32
    /// bytes.
    public static func isPublicKey(_ value: String) -> Bool {
        guard value.count == 44, let data = Data(base64Encoded: value) else {
            return false
        }
        return data.count == 32
    }
}

public enum UpdaterAvailability: Sendable, Equatable {
    case available
    /// The menu shows Check for Updates… disabled, with this reason.
    case unavailable(String)
}

/// Whether the app may start Sparkle with its Info.plist. A developer build
/// never updates itself: it is not a release and has no feed of its own. A
/// stamped build starts the updater only with a real key and exactly the
/// required settings, so a build with the placeholder key, or a plist edited
/// to weaken a setting, does not check for updates at all.
public func updaterAvailability(infoDictionary: [String: Any]?) -> UpdaterAvailability {
    let info = infoDictionary ?? [:]
    if AppVersion(infoDictionary: info).isDeveloperBuild {
        return .unavailable("Updates are off in developer builds.")
    }
    guard let key = info["SUPublicEDKey"] as? String, key != UpdateSettings.publicKeyPlaceholder, UpdateSettings.isPublicKey(key) else {
        return .unavailable("This build has no update key.")
    }
    guard let feed = info["SUFeedURL"] as? String, UpdateSettings.keyGeneration(feedURL: feed) != nil else {
        return .unavailable("This build has no valid update feed.")
    }
    let required = info["SURequireSignedFeed"] as? Bool == true
        && info["SUVerifyUpdateBeforeExtraction"] as? Bool == true
        && info["SUEnableSystemProfiling"] as? Bool == false
        && info["SUPromptUserOnFirstLaunch"] as? Bool == true
        && info["SUEnableAutomaticChecks"] == nil
    guard required else {
        return .unavailable("This build's update settings are not the release settings.")
    }
    return .available
}
