import CozySOCCore
import Foundation
import ServiceManagement

/// `SMAppService.agent(plistName:)` for the embedded
/// Contents/Library/LaunchAgents/com.cozysoc.controller.plist.
struct SMAppServiceRegistration: AgentRegistration {
    private var service: SMAppService { SMAppService.agent(plistName: ServiceIdentity.plistName) }

    func status() -> BackgroundServiceStatus {
        switch service.status {
        case .enabled: .enabled
        case .notRegistered: .notRegistered
        case .requiresApproval: .requiresApproval
        case .notFound: .notFound
        @unknown default: .unknown
        }
    }

    func register() throws {
        try service.register()
    }

    func unregister() async throws {
        try await service.unregister()
    }

    static func openLoginItemsSettings() {
        SMAppService.openSystemSettingsLoginItems()
    }
}

/// The fixed job `gui/<uid>/com.cozysoc.controller`, through the system
/// `/bin/launchctl` with the fixed subcommands `print` and `bootout`
/// (`LaunchctlKickstarter` adds `kickstart -k`). Only Repair… reads `print`'s
/// output, for the job's state and process ID.
struct LaunchctlJob: LaunchdJob {
    static let launchctl = "/bin/launchctl"
    static let timeout = 30.0

    var target: String { "gui/\(getuid())/\(ServiceIdentity.label)" }

    func isLoaded() async throws -> Bool {
        // `print` exits nonzero when the job is not loaded. Its output is not
        // a stable interface, so only the exit status is used.
        let result = try await ProcessRunner.run(Self.launchctl, ["print", target], timeout: Self.timeout)
        return result.status == 0
    }

    func bootout() async throws {
        // A nonzero exit includes "already unloading"; the caller confirms
        // with isLoaded, as `cozysoc service uninstall` does.
        _ = try await ProcessRunner.run(Self.launchctl, ["bootout", target], timeout: Self.timeout)
    }

    func runningState() async -> LaunchdJobState {
        // Short, since Repair… polls it within its own time limits.
        guard let result = try? await ProcessRunner.run(Self.launchctl, ["print", target], timeout: 5), result.status == 0 else {
            return .unknown
        }
        return launchdJobState(fromPrintOutput: result.stdout)
    }
}

/// ~/Library/LaunchAgents/com.cozysoc.controller.plist, written by
/// `cozysoc service install`.
struct FileDeveloperPlistStore: DeveloperPlistStore {
    static let maxReadBytes = 64 * 1024
    var path: String

    func inspect() throws -> DeveloperInstall? {
        guard let kind = try fileKind() else {
            return nil
        }
        guard kind == .typeRegular else {
            throw SimpleError("\(path) is not a regular file")
        }
        var stateDirectory: String?
        if let handle = FileHandle(forReadingAtPath: path) {
            defer { try? handle.close() }
            if let data = try? handle.read(upToCount: Self.maxReadBytes) {
                stateDirectory = DeveloperInstall.stateDirectory(fromPlist: data)
            }
        }
        // A developer item switched off in Login Items can make macOS refuse
        // the app's agent for a while after the plist is removed.
        let loginItem = SMAppService.statusForLegacyPlist(at: URL(fileURLWithPath: path))
        return DeveloperInstall(path: path, stateDirectory: stateDirectory, loginItemSwitchedOff: loginItem == .requiresApproval)
    }

    func remove() throws {
        guard try fileKind() == .typeRegular else {
            throw SimpleError("refusing to remove \(path) because it is not a regular file")
        }
        if unlink(path) != 0 {
            throw SimpleError("remove \(path): \(String(cString: strerror(errno)))")
        }
    }

    /// lstat, so a symlink is reported as one and never followed.
    private func fileKind() throws -> FileAttributeType? {
        do {
            let attributes = try FileManager.default.attributesOfItem(atPath: path)
            return attributes[.type] as? FileAttributeType
        } catch let error as NSError where error.domain == NSCocoaErrorDomain && error.code == NSFileReadNoSuchFileError {
            return nil
        }
    }
}

/// The controller launchd runs now, reached through the bundled `cozysoc`'s
/// local API client with fixed arguments: `status` and `controller restart`,
/// both on the app's state directory.
struct BundledControllerClient: RunningController, AnsweringController {
    var executable: String
    var stateDirectory: String

    func runningVersion() async throws -> String {
        let result = try await ProcessRunner.run(executable, ["status", "--state-dir", stateDirectory], timeout: 10)
        guard result.status == 0 else {
            throw SimpleError("cozysoc status exited \(result.status) (\(displayLine(String(decoding: result.stderr, as: UTF8.self))))")
        }
        guard let version = runningControllerVersion(fromStatusOutput: result.stdout) else {
            throw SimpleError("cozysoc status printed no readable controller version")
        }
        return version
    }

    func answeringProcess() async throws -> RunningProcess {
        let result = try await ProcessRunner.run(executable, ["status", "--state-dir", stateDirectory], timeout: 10)
        guard result.status == 0 else {
            throw SimpleError("cozysoc status exited \(result.status) (\(displayLine(String(decoding: result.stderr, as: UTF8.self))))")
        }
        guard let process = runningControllerProcess(fromStatusOutput: result.stdout) else {
            throw SimpleError("cozysoc status printed no readable controller version and process ID")
        }
        return process
    }

    func requestRestart() async throws {
        let result = try await ProcessRunner.run(executable, ["controller", "restart", "--state-dir", stateDirectory], timeout: 15)
        guard result.status == 0 else {
            throw SimpleError("cozysoc controller restart exited \(result.status) (\(displayLine(String(decoding: result.stderr, as: UTF8.self))))")
        }
    }
}

/// `/bin/launchctl kickstart -k gui/<uid>/com.cozysoc.controller`: restarts
/// the person's own job, which needs no root and changes no registration.
struct LaunchctlKickstarter: ControllerKickstarter {
    func kickstart() async throws {
        let target = "gui/\(getuid())/\(ServiceIdentity.label)"
        let result = try await ProcessRunner.run(LaunchctlJob.launchctl, ["kickstart", "-k", target], timeout: LaunchctlJob.timeout)
        guard result.status == 0 else {
            throw SimpleError("launchctl kickstart exited \(result.status) (\(displayLine(String(decoding: result.stderr, as: UTF8.self))))")
        }
    }
}

/// Runs the bundled `cozysoc version`.
struct BundledVersionReader: ControllerVersionReader {
    var executable: String

    func versionOutput() async throws -> String {
        let result = try await ProcessRunner.run(executable, ["version"], timeout: 10)
        guard result.status == 0 else {
            throw SimpleError("cozysoc version exited \(result.status) (\(displayLine(String(decoding: result.stderr, as: UTF8.self))))")
        }
        return String(decoding: result.stdout, as: UTF8.self)
    }
}

/// A process's executable and parent, from `proc_pidpath` and
/// `proc_pidinfo(PROC_PIDTBSDINFO)`, which need no privileges for the
/// person's own processes.
struct DarwinProcessInspector: ProcessInspector {
    func describe(pid: Int32) -> ProcessDescription? {
        var path = [CChar](repeating: 0, count: 4 * Int(MAXPATHLEN))
        guard proc_pidpath(pid, &path, UInt32(path.count)) > 0 else {
            return nil
        }
        var info = proc_bsdinfo()
        let size = Int32(MemoryLayout<proc_bsdinfo>.size)
        guard proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &info, size) == size else {
            return nil
        }
        return ProcessDescription(executablePath: Self.resolved(String(cString: path)), parentPID: Int32(bitPattern: info.pbi_ppid))
    }

    /// The path with symlinks resolved, or the path itself when that fails.
    static func resolved(_ path: String) -> String {
        guard let real = realpath(path, nil) else {
            return path
        }
        defer { free(real) }
        return String(cString: real)
    }
}
