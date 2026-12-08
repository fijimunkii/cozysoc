import CozySOCCore
import Foundation

/// Records every system call in order, so tests can assert both what happened
/// and what did not.
final class CallLog: @unchecked Sendable {
    private let lock = NSLock()
    private var entries: [String] = []

    func add(_ entry: String) {
        lock.lock()
        entries.append(entry)
        lock.unlock()
    }

    var all: [String] {
        lock.lock()
        defer { lock.unlock() }
        return entries
    }
}

final class FakeAgent: AgentRegistration, @unchecked Sendable {
    let log: CallLog
    var currentStatus: BackgroundServiceStatus
    var statusAfterRegister: BackgroundServiceStatus = .enabled
    var registerError: Error?
    /// Errors thrown by the first register calls, in order, before
    /// `registerError` applies.
    var registerErrors: [Error] = []
    /// The status every failed register leaves, as when another copy of the
    /// app registered the agent meanwhile.
    var statusAfterFailedRegister: BackgroundServiceStatus?
    var unregisterError: Error?
    /// What launchd reports once the app's agent is unregistered.
    var onUnregister: (() -> Void)?
    /// Runs after a register call that succeeds.
    var onRegister: (() -> Void)?
    /// Runs when unregister is called, before it fails or succeeds.
    var beforeUnregister: (() -> Void)?
    /// After this many more status reads, the status becomes
    /// `requiresApproval`, as when the person switches Cozy SOC off in
    /// Login Items.
    var withdrawApprovalAfterReads: Int?

    init(log: CallLog, status: BackgroundServiceStatus) {
        self.log = log
        self.currentStatus = status
    }

    func status() -> BackgroundServiceStatus {
        if let reads = withdrawApprovalAfterReads {
            if reads == 0 {
                currentStatus = .requiresApproval
                withdrawApprovalAfterReads = nil
            } else {
                withdrawApprovalAfterReads = reads - 1
            }
        }
        return currentStatus
    }

    func register() throws {
        log.add("register")
        if let error = registerErrors.isEmpty ? registerError : registerErrors.removeFirst() {
            if let statusAfterFailedRegister {
                currentStatus = statusAfterFailedRegister
            }
            throw error
        }
        currentStatus = statusAfterRegister
        onRegister?()
    }

    func unregister() async throws {
        log.add("unregister")
        beforeUnregister?()
        if let unregisterError {
            throw unregisterError
        }
        currentStatus = .notRegistered
        onUnregister?()
    }
}

final class FakeLaunchd: LaunchdJob, @unchecked Sendable {
    let log: CallLog
    var loaded: Bool
    /// Number of isLoaded answers that still report loaded after a bootout.
    var pollsBeforeUnload = 0
    var stuck = false
    var bootoutError: Error?
    var queryError: Error?
    private(set) var queries = 0
    /// The running instance's process ID while loaded; nil while loaded
    /// means launchd reports it not running.
    var pid: Int32?
    /// launchd's report cannot be read.
    var stateUnreadable = false
    /// Runs on every isLoaded query, for state that changes while the app
    /// waits for launchd.
    var onUnloadQuery: (() -> Void)?

    init(log: CallLog, loaded: Bool) {
        self.log = log
        self.loaded = loaded
    }

    func isLoaded() async throws -> Bool {
        queries += 1
        onUnloadQuery?()
        if let queryError {
            throw queryError
        }
        if loaded && unloadRequested && !stuck {
            if pollsBeforeUnload > 0 {
                pollsBeforeUnload -= 1
            } else {
                loaded = false
            }
        }
        return loaded
    }

    private var unloadRequested = false

    func requestUnload() {
        unloadRequested = true
    }

    func bootout() async throws {
        log.add("bootout")
        if let bootoutError {
            throw bootoutError
        }
        unloadRequested = true
    }

    func runningState() async -> LaunchdJobState {
        guard loaded, !stateUnreadable else {
            return .unknown
        }
        return pid.map { .running(pid: $0) } ?? .notRunning
    }
}

final class FakePlistStore: DeveloperPlistStore, @unchecked Sendable {
    let log: CallLog
    var install: DeveloperInstall?
    var inspectError: Error?
    var removeError: Error?

    init(log: CallLog, install: DeveloperInstall?) {
        self.log = log
        self.install = install
    }

    func inspect() throws -> DeveloperInstall? {
        if let inspectError {
            throw inspectError
        }
        return install
    }

    func remove() throws {
        log.add("remove-plist")
        if let removeError {
            throw removeError
        }
        install = nil
    }
}

struct FakeVersionReader: ControllerVersionReader {
    var output: String
    var error: Error?

    func versionOutput() async throws -> String {
        if let error {
            throw error
        }
        return output
    }
}

struct InstantSleeper: Sleeper {
    func sleep(seconds: Double) async {}
}

/// Records every requested wait without waiting, and advances a fake clock
/// by it. `asleepOnFirstWait` adds time the Mac spent asleep during the first
/// wait.
final class RecordingSleeper: Sleeper, @unchecked Sendable {
    private let lock = NSLock()
    private var waits: [Double] = []
    private var clock: Double = 1000
    var asleepOnFirstWait: Double = 0
    /// Runs after each wait, for state that changes while the app waits.
    var afterWait: (() -> Void)?

    func sleep(seconds: Double) async {
        lock.withLock {
            clock += seconds + (waits.isEmpty ? asleepOnFirstWait : 0)
            waits.append(seconds)
        }
        afterWait?()
    }

    var all: [Double] {
        lock.lock()
        defer { lock.unlock() }
        return waits
    }

    var now: Double {
        lock.lock()
        defer { lock.unlock() }
        return clock
    }
}

/// The error `SMAppService.register()` throws while macOS still remembers a
/// switched-off item with the same label.
let registrationRefusal = NSError(domain: NSPOSIXErrorDomain, code: Int(EPERM))

let developerVersionOutput = "cozysoc dev\nBuild channel: developer. This is an unsigned developer build, not a signed or supported release.\n"

struct Harness {
    let log = CallLog()
    let agent: FakeAgent
    let launchd: FakeLaunchd
    let plist: FakePlistStore
    var versionOutput = developerVersionOutput
    var versionError: Error?
    var appVersion = AppVersion(shortVersion: nil, build: nil)
    var mustMoveToApplications = false
    let paths = ServicePaths(home: "/Users/person")
    let sleeper = RecordingSleeper()

    init(status: BackgroundServiceStatus, loaded: Bool, install: DeveloperInstall?) {
        agent = FakeAgent(log: log, status: status)
        launchd = FakeLaunchd(log: log, loaded: loaded)
        plist = FakePlistStore(log: log, install: install)
        let job = launchd
        agent.onUnregister = { job.requestUnload() }
    }

    var coordinator: ServiceCoordinator {
        ServiceCoordinator(
            agent: agent,
            launchd: launchd,
            developerPlist: plist,
            versionReader: FakeVersionReader(output: versionOutput, error: versionError),
            appVersion: appVersion,
            paths: paths,
            controllerExecutable: "/Applications/Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc",
            mustMoveToApplications: mustMoveToApplications,
            sleeper: sleeper,
            stopTimeout: 1,
            pollInterval: 0.1,
            registrationRetryTimeout: 20,
            registrationRetryInterval: 5,
            now: { [sleeper] in sleeper.now }
        )
    }

    static let developerInstall = DeveloperInstall(
        path: "/Users/person/Library/LaunchAgents/com.cozysoc.controller.plist",
        stateDirectory: "/Users/person/Library/Application Support/cozysoc"
    )
}
