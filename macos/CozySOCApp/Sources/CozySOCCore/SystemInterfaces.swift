import Foundation

/// Reads the registration status only. The launch-time version check gets
/// this and nothing that could change the registration: an update never
/// unregisters the controller (ADR 0012 §4).
public protocol AgentStatusReader: Sendable {
    func status() -> BackgroundServiceStatus
}

/// The app's `SMAppService.agent(plistName:)` registration for the fixed
/// controller plist. The real implementation lives in the app target.
public protocol AgentRegistration: AgentStatusReader {
    func register() throws
    func unregister() async throws
}

/// The controller that launchd is running now, reached through its local API
/// by the bundled `cozysoc` (`cozysoc status`, `cozysoc controller restart`).
/// That controller may be an older build than the bundled one.
public protocol RunningController: Sendable {
    /// The `controller_version` the running controller reports. Throws when
    /// it does not answer.
    func runningVersion() async throws -> String
    /// Asks the running controller to stop cleanly so launchd's `KeepAlive`
    /// starts the bundled one. Throws when it does not answer.
    func requestRestart() async throws
}

/// The controller that answered `cozysoc status`: its version and process ID.
public struct RunningProcess: Sendable, Equatable {
    public var version: String
    public var pid: Int32

    public init(version: String, pid: Int32) {
        self.version = version
        self.pid = pid
    }
}

/// The controller that answers on the app's state directory, as Repair… sees
/// it. Any controller started on that directory answers there, so Repair…
/// also checks which process answered (`ProcessInspector`).
public protocol AnsweringController: Sendable {
    /// Throws when no controller answers.
    func answeringProcess() async throws -> RunningProcess
}

/// What the system reports about a process: its executable and its parent.
public struct ProcessDescription: Sendable, Equatable {
    /// The executable's path with symlinks resolved.
    public var executablePath: String
    public var parentPID: Int32

    public init(executablePath: String, parentPID: Int32) {
        self.executablePath = executablePath
        self.parentPID = parentPID
    }
}

/// Reads a process's executable and parent (`proc_pidpath`, `proc_pidinfo`).
public protocol ProcessInspector: Sendable {
    /// Nil when the process is gone or cannot be read.
    func describe(pid: Int32) -> ProcessDescription?
}

/// `launchctl kickstart -k gui/<uid>/com.cozysoc.controller`, the fallback
/// when the running controller does not answer a restart request. It needs no
/// root for the person's own job and changes no registration.
public protocol ControllerKickstarter: Sendable {
    func kickstart() async throws
}

/// The launchd job `com.cozysoc.controller` in the person's `gui/<uid>`
/// domain. The real implementation runs `/bin/launchctl` with fixed arguments.
public protocol LaunchdJob: Sendable {
    /// Whether launchd has a job with the label loaded.
    func isLoaded() async throws -> Bool
    /// Asks launchd to unload the job. Callers confirm with `isLoaded`.
    func bootout() async throws
    /// The process ID of the job's running instance, or nil when launchd
    /// reports none: the job is not loaded, not running, or its report could
    /// not be read.
    func runningPID() async -> Int32?
}

/// Reads the job's own `pid = N` line, one tab deep, from `launchctl print`.
/// The output is not a stable interface, so anything else gives nil, which
/// callers treat as unknown.
public func launchdJobPID(fromPrintOutput data: Data) -> Int32? {
    guard data.count <= 256 * 1024 else {
        return nil
    }
    for line in String(decoding: data, as: UTF8.self).split(separator: "\n", omittingEmptySubsequences: false) {
        guard line.hasPrefix("\tpid = ") else {
            continue
        }
        let digits = line.dropFirst("\tpid = ".count)
        guard !digits.isEmpty, digits.allSatisfy({ $0.isASCII && $0.isNumber }), let pid = Int32(digits), pid > 1 else {
            return nil
        }
        return pid
    }
    return nil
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
    /// Login Items shows the developer service as switched off
    /// (`SMAppService.statusForLegacyPlist(at:)` reports `.requiresApproval`).
    /// macOS can then refuse the app's agent, which has the same label, until
    /// it forgets the removed developer item, about a minute later.
    public var loginItemSwitchedOff: Bool

    public init(path: String, stateDirectory: String?, loginItemSwitchedOff: Bool = false) {
        self.path = path
        self.stateDirectory = stateDirectory
        self.loginItemSwitchedOff = loginItemSwitchedOff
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

/// Whether a registration error is macOS refusing the agent outright:
/// `SMAppService.register()` throws POSIX `EPERM` when the Login Items
/// database still holds a switched-off item with the same label, such as a
/// developer agent whose plist was just removed. It stops once macOS forgets
/// that item, so after replacing a developer install the registration is
/// worth retrying.
public func isRegistrationRefusal(_ error: Error) -> Bool {
    let error = error as NSError
    return error.domain == NSPOSIXErrorDomain && error.code == Int(EPERM)
}

/// A readable one-line description of an error from a system interface.
public func describe(_ error: Error) -> String {
    if let simple = error as? SimpleError {
        return displayLine(simple.description)
    }
    return displayLine((error as NSError).localizedDescription)
}
