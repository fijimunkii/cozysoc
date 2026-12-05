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
/// `/bin/launchctl` with the fixed subcommands `print` and `bootout`.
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
        return DeveloperInstall(path: path, stateDirectory: stateDirectory)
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
