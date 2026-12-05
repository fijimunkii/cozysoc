import Foundation

/// The app's `SMAppService.agent(plistName:)` registration for the fixed
/// controller plist. The real implementation lives in the app target.
public protocol AgentRegistration: Sendable {
    func status() -> BackgroundServiceStatus
    func register() throws
    func unregister() async throws
}

/// The launchd job `com.cozysoc.controller` in the person's `gui/<uid>`
/// domain. The real implementation runs `/bin/launchctl` with fixed arguments.
public protocol LaunchdJob: Sendable {
    /// Whether launchd has a job with the label loaded.
    func isLoaded() async throws -> Bool
    /// Asks launchd to unload the job. Callers confirm with `isLoaded`.
    func bootout() async throws
}

/// The plist `cozysoc service install` writes under ~/Library/LaunchAgents.
public protocol DeveloperPlistStore: Sendable {
    /// Returns nil when there is no file at the path. Throws when something
    /// is there that is not a regular file.
    func inspect() throws -> DeveloperInstall?
    func remove() throws
}

/// Runs the bundled `cozysoc version` and returns its standard output.
public protocol ControllerVersionReader: Sendable {
    func versionOutput() async throws -> String
}

public protocol Sleeper: Sendable {
    func sleep(seconds: Double) async
}

public struct TaskSleeper: Sleeper {
    public init() {}
    public func sleep(seconds: Double) async {
        try? await Task.sleep(nanoseconds: UInt64(seconds * 1_000_000_000))
    }
}

/// A developer LaunchAgent found on disk. Its contents are untrusted and only
/// shown, never run.
public struct DeveloperInstall: Sendable, Equatable {
    public var path: String
    /// The `--state-dir` the definition names, when it could be read.
    public var stateDirectory: String?

    public init(path: String, stateDirectory: String?) {
        self.path = path
        self.stateDirectory = stateDirectory
    }

    /// Reads `--state-dir` from a plist's ProgramArguments, if present.
    public static func stateDirectory(fromPlist data: Data) -> String? {
        guard let plist = try? PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any],
              let arguments = plist["ProgramArguments"] as? [String],
              let index = arguments.firstIndex(of: "--state-dir"), index + 1 < arguments.count
        else {
            return nil
        }
        return arguments[index + 1]
    }
}

public struct SimpleError: Error, Sendable, Equatable, CustomStringConvertible {
    public var description: String
    public init(_ description: String) {
        self.description = description
    }
}

/// A readable one-line description of an error from a system interface.
public func describe(_ error: Error) -> String {
    if let simple = error as? SimpleError {
        return displayLine(simple.description)
    }
    return displayLine((error as NSError).localizedDescription)
}
