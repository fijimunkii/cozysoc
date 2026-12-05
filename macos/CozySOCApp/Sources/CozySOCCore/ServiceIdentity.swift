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
    /// The app's bundle identifier. It equals the label, as the developer
    /// bundle's does, so the agent's `AssociatedBundleIdentifiers` names the
    /// same app identity in both install paths (TN3179).
    public static let bundleIdentifier = "com.cozysoc.controller"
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
    return "'" + value.replacingOccurrences(of: "'", with: "'\\''") + "'"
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
