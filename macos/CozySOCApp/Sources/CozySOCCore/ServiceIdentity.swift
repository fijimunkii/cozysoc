import Foundation

/// Fixed names shared by the app, its embedded LaunchAgent and the developer
/// `cozysoc service install` path. Nothing here comes from a caller.
public enum ServiceIdentity {
    /// The launchd label of the controller agent, for both the developer
    /// install and the app's `SMAppService` registration.
    public static let label = "com.cozysoc.controller"
    /// The file under `Contents/Library/LaunchAgents` that `SMAppService.agent`
    /// names.
    public static let plistName = "com.cozysoc.controller.plist"
    /// The controller app's bundle identifier, which equals the label. The
    /// controller is that app's main executable, so macOS attributes the
    /// service's local network traffic to it and records the Local Network
    /// grant for it (TN3179). The agent's `AssociatedBundleIdentifiers` names
    /// it in both install paths.
    public static let bundleIdentifier = "com.cozysoc.controller"
    /// The outer Cozy SOC.app's bundle identifier, whose main executable is
    /// this menu-bar app. It differs from the controller's so that each
    /// identity has exactly one main executable.
    public static let appBundleIdentifier = "com.cozysoc.app"
    /// The controller app inside Cozy SOC.app, where Apple places helper
    /// apps.
    public static let controllerAppPath = "Contents/Helpers/Cozy SOC Controller.app"
    /// The controller inside Cozy SOC.app: the controller app's main
    /// executable, which the agent's `BundleProgram` names.
    public static let controllerExecutablePath = controllerAppPath + "/Contents/MacOS/cozysoc"
}

/// Per-user locations the controller uses by default. The app's agent runs
/// `serve` without per-user arguments, so the controller works these out from
/// the home directory itself (ADR 0012 §2).
public struct ServicePaths: Sendable, Equatable {
    public var home: String

    public init(home: String) {
        self.home = home
    }

    /// The plist `cozysoc service install` writes.
    public var developerPlist: String { join(home, "Library/LaunchAgents/\(ServiceIdentity.label).plist") }
    /// `os.UserConfigDir()/cozysoc`, the controller's default state directory.
    public var stateDirectory: String { join(home, "Library/Application Support/cozysoc") }
    /// The directory of `controller.log` and `controller.crash.log`.
    public var logDirectory: String { join(home, "Library/Logs/cozysoc") }

    private func join(_ base: String, _ rest: String) -> String {
        base.hasSuffix("/") ? base + rest : base + "/" + rest
    }
}

/// Quotes a path for pasting into a POSIX shell, as `cozysoc` does for the
/// commands it prints.
public func shellQuote(_ value: String) -> String {
    let safe = Set("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-")
    if !value.isEmpty && value.allSatisfy({ safe.contains($0) }) {
        return value
    }
    // Per Unicode scalar: an apostrophe followed by a combining mark is one
    // Character to Swift and Foundation but still a quote to the shell.
    var quoted = "'"
    for scalar in value.unicodeScalars {
        if scalar == "'" {
            quoted += "'\\''"
        } else {
            quoted.unicodeScalars.append(scalar)
        }
    }
    return quoted + "'"
}

/// Keeps one bounded printable line of untrusted text (process output, file
/// contents, error descriptions) for a dialog.
public func displayLine(_ text: String, limit: Int = 200) -> String {
    let firstLine = text.split(whereSeparator: \.isNewline).first.map(String.init) ?? ""
    let printable = String(firstLine.unicodeScalars.filter { $0.value >= 0x20 && $0.value != 0x7f }.map(Character.init))
        .trimmingCharacters(in: .whitespaces)
    if printable.isEmpty {
        return "no message"
    }
    return printable.count > limit ? String(printable.prefix(limit)) + "…" : printable
}
