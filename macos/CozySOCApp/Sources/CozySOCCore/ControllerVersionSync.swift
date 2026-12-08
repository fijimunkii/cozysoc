import Foundation

/// What the launch-time check of ADR 0012 §4 did.
public enum ControllerSyncOutcome: Sendable, Equatable {
    /// Nothing to check: the service is not on, or the running controller is
    /// not this app's.
    case skipped(String)
    /// The running controller already reports the bundled version.
    case matched(version: String)
    /// The running controller did not answer `cozysoc status`, so its version
    /// is unknown and it was left alone.
    case notAnswering(String)
    /// The bundled controller's version could not be read.
    case bundledVersionUnreadable(String)
    /// The controller stopped on request and the bundled version now answers.
    case restarted(from: String, to: String)
    /// The controller did not answer the restart request; launchd restarted
    /// the job and the bundled version now answers.
    case kickstarted(from: String, to: String)
    /// A restart was requested, or launchd was asked to restart the job, but
    /// the bundled version did not answer in time.
    case unconfirmed(from: String, to: String, detail: String)
    /// Neither the controller nor launchd accepted a restart.
    case failed(from: String, to: String, detail: String)

    /// One line for the app's log. The versions come from the controller and
    /// have been checked as version tokens; details are display lines.
    public var logMessage: String {
        switch self {
        case .skipped(let reason):
            return "controller version check skipped: \(reason)"
        case .matched(let version):
            return "running controller matches the bundled version \(version)"
        case .notAnswering(let detail):
            return "running controller did not answer, so its version is unknown; left alone: \(detail)"
        case .bundledVersionUnreadable(let detail):
            return "bundled controller version unreadable; nothing restarted: \(detail)"
        case .restarted(let from, let to):
            return "running controller \(from) restarted on request; \(to) now answers"
        case .kickstarted(let from, let to):
            return "running controller \(from) did not answer a restart request; launchd restarted it and \(to) now answers"
        case .unconfirmed(let from, let to, let detail):
            return "restart of running controller \(from) for \(to) not confirmed: \(detail)"
        case .failed(let from, let to, let detail):
            return "running controller \(from) could not be restarted for \(to): \(detail)"
        }
    }
}

/// The launch-time check of ADR 0012 §4. Sparkle may replace the app without
/// relaunching anything, and macOS keeps the old controller running from its
/// replaced file. When the new menu app starts, it compares the controller
/// launchd is running with the bundled one and, when they differ, asks the
/// running one to restart so `KeepAlive` starts the bundled build from the
/// same `BundleProgram` path.
///
/// It never registers or unregisters the agent: it only reads the
/// registration status, and the controller stays registered throughout.
public struct ControllerVersionSync: Sendable {
    public var agent: AgentStatusReader
    public var developerPlist: DeveloperPlistStore
    public var bundledVersion: ControllerVersionReader
    public var running: RunningController
    public var kickstarter: ControllerKickstarter
    /// `AppLocation.mustMoveToApplications`: a temporary copy or a mounted
    /// volume is not the app the service was registered from.
    public var mustMoveToApplications: Bool
    public var sleeper: Sleeper
    /// How long the running controller may take to answer `cozysoc status`,
    /// for example while it starts at login beside this app.
    public var answerTimeout: Double
    /// How long the bundled version may take to answer after a restart: the
    /// clean stop, plus launchd's 10-second `ThrottleInterval`, plus startup.
    public var confirmTimeout: Double
    public var pollInterval: Double

    public init(
        agent: AgentStatusReader,
        developerPlist: DeveloperPlistStore,
        bundledVersion: ControllerVersionReader,
        running: RunningController,
        kickstarter: ControllerKickstarter,
        mustMoveToApplications: Bool = false,
        sleeper: Sleeper = TaskSleeper(),
        answerTimeout: Double = 15,
        confirmTimeout: Double = 45,
        pollInterval: Double = 1
    ) {
        self.agent = agent
        self.developerPlist = developerPlist
        self.bundledVersion = bundledVersion
        self.running = running
        self.kickstarter = kickstarter
        self.mustMoveToApplications = mustMoveToApplications
        self.sleeper = sleeper
        self.answerTimeout = answerTimeout
        self.confirmTimeout = confirmTimeout
        self.pollInterval = pollInterval
    }

    public func run() async -> ControllerSyncOutcome {
        guard agent.status() == .enabled else {
            return .skipped("the background service is not on")
        }
        if mustMoveToApplications {
            return .skipped("this copy of the app is not the one the service runs from")
        }
        do {
            if try developerPlist.inspect() != nil {
                return .skipped("a developer service with the same label is installed, so the running controller may not be this app's")
            }
        } catch {
            return .skipped("the developer service definition could not be checked: \(describe(error))")
        }

        let bundled: String
        do {
            let output = try await bundledVersion.versionOutput()
            guard let parsed = ControllerVersion.parse(output) else {
                return .bundledVersionUnreadable("unexpected output (\(displayLine(output)))")
            }
            bundled = parsed.version
        } catch {
            return .bundledVersionUnreadable(describe(error))
        }

        let current: String
        switch await waitForAnswer(timeout: answerTimeout) {
        case .answered(let version):
            current = version
        case .failed(let detail):
            return .notAnswering(detail)
        }
        if Self.same(current, bundled) {
            return .matched(version: bundled)
        }

        // A mismatch the controller confirmed by answering: ask it to stop,
        // and fall back to launchd only when it does not answer that.
        var kickstarted = false
        do {
            try await running.requestRestart()
        } catch {
            let requestError = describe(error)
            do {
                try await kickstarter.kickstart()
                kickstarted = true
            } catch {
                return .failed(from: current, to: bundled, detail: "restart request: \(requestError); launchctl kickstart: \(describe(error))")
            }
        }
        switch await waitForVersion(bundled, timeout: confirmTimeout) {
        case .answered:
            return kickstarted ? .kickstarted(from: current, to: bundled) : .restarted(from: current, to: bundled)
        case .failed(let detail):
            return .unconfirmed(from: current, to: bundled, detail: detail)
        }
    }

    // MARK: Polling

    private enum Answer {
        case answered(String)
        case failed(String)
    }

    private func attempts(_ timeout: Double) -> Int {
        max(1, Int((timeout / pollInterval).rounded(.up)))
    }

    /// Asks for the running version until it answers or `timeout` passes.
    private func waitForAnswer(timeout: Double) async -> Answer {
        var lastError = "no answer"
        let total = attempts(timeout)
        for attempt in 0...total {
            do {
                let version = try await running.runningVersion()
                guard ControllerVersion.isVersionToken(version) else {
                    return .failed("the controller reported an unreadable version (\(displayLine(version)))")
                }
                return .answered(version)
            } catch {
                lastError = describe(error)
            }
            if attempt < total {
                await sleeper.sleep(seconds: pollInterval)
            }
        }
        return .failed(lastError)
    }

    /// Waits until the running controller answers with `version`.
    private func waitForVersion(_ version: String, timeout: Double) async -> Answer {
        switch await ControllerVersionPoller(running: running, sleeper: sleeper, pollInterval: pollInterval).wait(for: version, timeout: timeout) {
        case .answered(let answered): return .answered(answered)
        case .failed(let detail): return .failed(detail)
        }
    }

    /// Versions compare as `checkVersions` compares them, ignoring a leading
    /// `v`. A developer build on both sides reports "dev" and matches: there
    /// is no version to compare, and the controller's own executable watch
    /// restarts it when its file changes.
    static func same(_ a: String, _ b: String) -> Bool {
        let strip = { (value: String) in value.hasPrefix("v") ? String(value.dropFirst()) : value }
        return strip(a) == strip(b)
    }
}

/// Reads `controller_version` from `cozysoc status`, which prints the
/// controller's status object as JSON. The output is untrusted: only a
/// version token is accepted.
public func runningControllerVersion(fromStatusOutput data: Data) -> String? {
    guard data.count <= 64 * 1024,
          let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
          let version = object["controller_version"] as? String,
          ControllerVersion.isVersionToken(version)
    else {
        return nil
    }
    return version
}

/// Reads `controller_version` and `pid` from `cozysoc status`. The output is
/// untrusted: only a version token and a positive process ID are accepted.
public func runningControllerProcess(fromStatusOutput data: Data) -> RunningProcess? {
    guard data.count <= 64 * 1024,
          let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
          let version = object["controller_version"] as? String,
          ControllerVersion.isVersionToken(version),
          let number = object["pid"] as? NSNumber,
          CFGetTypeID(number) == CFNumberGetTypeID(),
          !CFNumberIsFloatType(number),
          let pid = Int32(exactly: number.int64Value), pid > 1
    else {
        return nil
    }
    return RunningProcess(version: version, pid: pid)
}
