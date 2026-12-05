import Foundation

/// The app's own version, from its Info.plist.
public struct AppVersion: Sendable, Equatable {
    /// `CFBundleShortVersionString`, unset in developer builds.
    public var shortVersion: String?
    /// `CFBundleVersion`, unset in developer builds.
    public var build: String?

    /// What the cmd/cozysoc/macos Info.plist templates render for an unstamped
    /// build, whose controller prints `cozysoc dev`.
    public static let unstampedShortVersion = "0.0.0"
    public static let unstampedBuild = "0"

    public init(shortVersion: String?, build: String?) {
        let shortVersion = Self.normalized(shortVersion)
        let build = Self.normalized(build)
        // Only the pair means unstamped; 0.0.0 with a real build number is a
        // stamped version like any other.
        if shortVersion == Self.unstampedShortVersion, build == Self.unstampedBuild {
            self.shortVersion = nil
            self.build = nil
        } else {
            self.shortVersion = shortVersion
            self.build = build
        }
    }

    public init(infoDictionary: [String: Any]?) {
        self.init(
            shortVersion: infoDictionary?["CFBundleShortVersionString"] as? String,
            build: infoDictionary?["CFBundleVersion"] as? String
        )
    }

    /// A developer build carries no version: both keys are unset, set to
    /// "dev", or set to the unstamped 0.0.0 and 0 that the bundle build
    /// renders.
    public var isDeveloperBuild: Bool { shortVersion == nil && build == nil }

    private static func normalized(_ value: String?) -> String? {
        guard let trimmed = value?.trimmingCharacters(in: .whitespaces), !trimmed.isEmpty, trimmed != "dev" else {
            return nil
        }
        return trimmed
    }
}

/// What `cozysoc version` reported.
public struct ControllerVersion: Sendable, Equatable {
    public var version: String
    public var build: String?

    public init(version: String, build: String?) {
        self.version = version
        self.build = build
    }

    public var isDeveloperBuild: Bool { version == "dev" }

    /// Parses `cozysoc version` output. The first line is `cozysoc VERSION`,
    /// optionally followed by `(BUILD)` or `(build BUILD)`; a later line
    /// `Build: BUILD` or `Build number: BUILD` also gives the build. Today's
    /// developer build prints `cozysoc dev`.
    public static func parse(_ output: String) -> ControllerVersion? {
        let lines = output.split(whereSeparator: \.isNewline).map { $0.trimmingCharacters(in: .whitespaces) }
        guard let first = lines.first else {
            return nil
        }
        let words = first.split(separator: " ", omittingEmptySubsequences: true).map(String.init)
        guard words.count >= 2, words[0] == "cozysoc", isVersionToken(words[1]) else {
            return nil
        }
        var build: String?
        let rest = words.dropFirst(2).joined(separator: " ")
        if !rest.isEmpty {
            guard rest.hasPrefix("("), rest.hasSuffix(")") else {
                return nil
            }
            var inner = rest.dropFirst().dropLast()
            if inner.hasPrefix("build ") {
                inner = inner.dropFirst("build ".count)
            }
            guard isBuildToken(inner) else {
                return nil
            }
            build = String(inner)
        }
        for line in lines.dropFirst() {
            for prefix in ["Build number: ", "Build: "] where line.hasPrefix(prefix) {
                let value = line.dropFirst(prefix.count)
                guard isBuildToken(value), build == nil || build == String(value) else {
                    return nil
                }
                build = String(value)
            }
        }
        return ControllerVersion(version: words[1], build: build)
    }

    private static func isVersionToken(_ token: String) -> Bool {
        (1...64).contains(token.count) && token.unicodeScalars.allSatisfy { scalar in
            switch scalar {
            case "A"..."Z", "a"..."z", "0"..."9", ".", "-", "+", "_": true
            default: false
            }
        }
    }

    private static func isBuildToken(_ token: Substring) -> Bool {
        (1...32).contains(token.count) && token.unicodeScalars.allSatisfy { ("0"..."9").contains($0) || $0 == "." }
    }
}

public enum VersionCheckResult: Sendable, Equatable {
    case match(String)
    case mismatch(String)

    public var allowsRegistration: Bool {
        if case .match = self { return true }
        return false
    }
}

/// Decides whether the app may register the bundled controller (ADR 0012 §3:
/// the menu app refuses to register a controller whose version differs from
/// its own).
///
/// Developer builds carry no version on either side: the app's Info.plist has
/// no version keys, or the unstamped 0.0.0 and 0, and `cozysoc version` prints
/// "dev" when the binary is built
/// without `-ldflags` stamping and with `-buildvcs=false`. A developer app
/// with a developer controller is treated as a match. A developer build on
/// one side only is a mismatch, and so is a binary built with VCS stamping,
/// which reports a Go pseudo-version.
public func checkVersions(app: AppVersion, controllerOutput: String) -> VersionCheckResult {
    guard let controller = ControllerVersion.parse(controllerOutput) else {
        return .mismatch("The bundled controller did not report a version this app can read (\(displayLine(controllerOutput))).")
    }
    if (app.shortVersion == nil) != (app.build == nil) {
        return .mismatch("The app's Info.plist gives a release value for only one of CFBundleShortVersionString and CFBundleVersion; the other is missing or \"dev\". Reinstall the app.")
    }
    switch (app.isDeveloperBuild, controller.isDeveloperBuild) {
    case (true, true):
        return .match("Developer build: neither the app nor the controller carries a version, so they are treated as the same build.")
    case (true, false):
        return .mismatch("This is a developer build of the app, but the bundled controller reports version \(controller.version). Rebuild them together.")
    case (false, true):
        return .mismatch("The app is version \(app.shortVersion ?? "") (\(app.build ?? "")), but the bundled controller is a developer build. Reinstall the app.")
    case (false, false):
        break
    }
    guard let shortVersion = app.shortVersion, let appBuild = app.build else {
        return .mismatch("The app's Info.plist has no version. Reinstall the app.")
    }
    let strip = { (value: String) in value.hasPrefix("v") ? String(value.dropFirst()) : value }
    guard strip(shortVersion) == strip(controller.version) else {
        return .mismatch("The app is version \(shortVersion), but the bundled controller is version \(controller.version). Reinstall the app.")
    }
    guard let controllerBuild = controller.build else {
        return .mismatch("The bundled controller reports version \(controller.version) without a build number, so it cannot be matched to app build \(appBuild). Reinstall the app.")
    }
    guard controllerBuild == appBuild else {
        return .mismatch("The app is build \(appBuild), but the bundled controller is build \(controllerBuild). Reinstall the app.")
    }
    return .match("The app and the bundled controller are both version \(shortVersion) (\(appBuild)).")
}
