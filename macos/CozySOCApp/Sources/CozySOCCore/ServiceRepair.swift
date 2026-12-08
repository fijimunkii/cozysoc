import Foundation

/// The step of a repair that failed.
public enum RepairStep: Sendable, Equatable {
    case unregister
    case register
    case confirm
}

/// What **Repair…** did.
public enum RepairOutcome: Sendable, Equatable {
    /// This copy runs from a temporary copy or a mounted volume; nothing was
    /// checked or changed.
    case refusedLocation
    /// The service is not on, so there is nothing to repair; the status says
    /// what to do instead. Nothing was changed.
    case notOn(BackgroundServiceStatus)
    /// A developer service with the same label is installed, so the job
    /// launchd runs under the label may not be this app's.
    case refusedDeveloperInstall(path: String, changed: Bool)
    case refusedDeveloperPlist(String)
    /// The bundled controller is missing, unreadable or not this app's
    /// version, so registering it again would not help.
    case damagedApp(String)
    /// A controller that launchd does not run from this app answers on the
    /// state directory, so the service's controller cannot start.
    /// `reregistered` says whether Repair… had registered the service again.
    case otherController(String, reregistered: Bool)
    /// The controller launchd runs from this app already answers as the
    /// bundled version.
    case healthy(version: String)
    /// launchd restarted the job and the bundled version now answers.
    case restarted(version: String)
    /// The service was registered again and the bundled version now answers.
    case reregistered(version: String)
    /// The service is registered but macOS needs approval before it runs.
    case needsApproval
    /// The registration changed while repairing, for example another copy of
    /// the app turned the service off.
    case changedMeanwhile(BackgroundServiceStatus)
    case failed(step: RepairStep, detail: String, remaining: String)
}

/// **Repair…** (issue #28's repair criterion): brings a background service
/// that is on back to the one this copy of the app defines, without touching
/// data. In order, stopping at the first step that works:
///
/// 1. checks that this copy may manage the service, that no developer service
///    shares the label, and that the bundled controller reports this app's
///    version, as Turn On does;
/// 2. asks which controller answers on the state directory: if it is the
///    bundled executable, run by launchd, at the bundled version, nothing is
///    changed; if it is another process, nothing is changed either, since
///    restarting or registering the service cannot displace it;
/// 3. `launchctl kickstart -k` restarts the job, and the bundled controller
///    must answer;
/// 4. the agent is unregistered, launchd must confirm the job stopped, the
///    agent is registered again, and the bundled controller must answer.
///
/// Before each change it reads the registration and the developer plist
/// again, so a change made meanwhile, by another copy of the app or by
/// `cozysoc service install`, stops the repair. It never removes a developer
/// service, never deletes data or credentials and never runs anything but the
/// bundled controller and `launchctl`.
public struct ServiceRepair: Sendable {
    public var coordinator: ServiceCoordinator
    public var controller: AnsweringController
    public var processes: ProcessInspector
    public var kickstarter: ControllerKickstarter
    /// The bundled controller's path with symlinks resolved, as
    /// `ProcessInspector` reports executables.
    public var expectedExecutable: String
    /// How long, in seconds on `coordinator.now`, the controller may take to
    /// answer before it counts as not answering. Each status call counts.
    public var probeTimeout: Double
    /// How long the bundled controller may take to answer after a restart or
    /// a new registration: launchd's 10-second `ThrottleInterval` plus startup.
    public var confirmTimeout: Double
    public var pollInterval: Double

    public init(
        coordinator: ServiceCoordinator,
        controller: AnsweringController,
        processes: ProcessInspector,
        kickstarter: ControllerKickstarter,
        expectedExecutable: String,
        probeTimeout: Double = 10,
        confirmTimeout: Double = 45,
        pollInterval: Double = 1
    ) {
        self.coordinator = coordinator
        self.controller = controller
        self.processes = processes
        self.kickstarter = kickstarter
        self.expectedExecutable = expectedExecutable
        self.probeTimeout = probeTimeout
        self.confirmTimeout = confirmTimeout
        self.pollInterval = pollInterval
    }

    public func run() async -> RepairOutcome {
        if coordinator.mustMoveToApplications {
            return .refusedLocation
        }
        let status = coordinator.agent.status()
        guard status == .enabled else {
            return .notOn(status)
        }
        if let refusal = developerInstallRefusal(.unchanged) {
            return refusal
        }

        let bundled: String
        do {
            let output = try await coordinator.versionReader.versionOutput()
            if case .mismatch(let reason) = checkVersions(app: coordinator.appVersion, controllerOutput: output) {
                return .damagedApp(reason)
            }
            guard let parsed = ControllerVersion.parse(output) else {
                return .damagedApp("The bundled controller printed an unexpected version (\(displayLine(output))).")
            }
            bundled = parsed.version
        } catch {
            return .damagedApp("The bundled controller's version could not be read: \(describe(error)).")
        }

        switch await waitForBundled(bundled, timeout: probeTimeout) {
        case .bundled:
            return stillOn(.healthy(version: bundled))
        case .other(let detail):
            return stillOn(.otherController(detail, reregistered: false))
        case .failed:
            break
        }

        // Restart the job from the registered definition. A failed or
        // unhelpful kickstart is not final: registering again may still work.
        if let stop = changedSinceStart(.unchanged) {
            return stop
        }
        if (try? await kickstarter.kickstart()) != nil {
            switch await waitForBundled(bundled, timeout: confirmTimeout) {
            case .bundled:
                return stillOn(.restarted(version: bundled))
            case .other(let detail):
                return stillOn(.otherController(detail, reregistered: false))
            case .failed:
                break
            }
        }

        if let stop = changedSinceStart(.maybeRestarted) {
            return stop
        }
        do {
            try await coordinator.agent.unregister()
        } catch {
            // Another copy may have turned the service off meanwhile, which
            // also makes this unregister fail.
            let now = coordinator.agent.status()
            if now != .enabled {
                return .changedMeanwhile(now)
            }
            return .failed(step: .unregister, detail: describe(error), remaining: "The service is still registered. Your data is kept. Choose Repair… again, or turn Cozy SOC off in System Settings > General > Login Items.")
        }
        switch await coordinator.confirmStopped(unregistered: true) {
        case .stopped:
            break
        case .unregisteredDeveloperInstallRemains(let path):
            return .refusedDeveloperInstall(path: path, changed: true)
        case .failed(let detail, let remaining):
            return .failed(step: .unregister, detail: detail, remaining: remaining + " Your data is kept. Choose Turn On once launchd has stopped it.")
        }

        // `cozysoc service install` may have written its plist while launchd
        // stopped the job; registering now would take its label.
        if let refusal = developerInstallRefusal(.unregistered) {
            return refusal
        }
        do {
            try coordinator.agent.register()
        } catch {
            switch coordinator.agent.status() {
            case .notRegistered, .notFound:
                return .failed(step: .register, detail: describe(error), remaining: "The service was turned off to register it again, so no Cozy SOC service is registered now. Your data is kept. Choose Turn On to try again, and check that Cozy SOC is allowed in System Settings > General > Login Items & Extensions.")
            case .requiresApproval:
                return .needsApproval
            case .enabled, .unknown:
                return .failed(step: .register, detail: describe(error), remaining: "The service is registered again, possibly by another copy of Cozy SOC, which then runs the controller from that copy. Quit other copies of Cozy SOC, then choose Repair… again. Your data is kept.")
            }
        }
        if coordinator.agent.status() == .requiresApproval {
            return .needsApproval
        }
        switch await waitForBundled(bundled, timeout: confirmTimeout) {
        case .bundled:
            return stillOn(.reregistered(version: bundled))
        case .other(let detail):
            return stillOn(.otherController(detail, reregistered: true))
        case .failed(let detail):
            switch coordinator.agent.status() {
            case .enabled:
                return .failed(step: .confirm, detail: "The service was registered again, but its controller did not answer as \(bundled) \(detail).", remaining: Self.reinstallAdvice)
            case .requiresApproval:
                return .needsApproval
            case let other:
                return .changedMeanwhile(other)
            }
        }
    }

    /// What to do when registering again did not help: the app itself may be
    /// damaged, and only a fresh copy replaces it.
    public static let reinstallAdvice = "Your data is kept. Download Cozy SOC again from its GitHub Releases page, replace the app in Applications, open it and choose Repair… again."

    // MARK: Checks made again before each change

    /// A success holds only while the service is still on: approval can be
    /// withdrawn, or another copy can turn it off, while a reply is in flight.
    private func stillOn(_ success: RepairOutcome) -> RepairOutcome {
        switch coordinator.agent.status() {
        case .enabled: return success
        case .requiresApproval: return .needsApproval
        case let other: return .changedMeanwhile(other)
        }
    }

    /// How far a repair got before a check stopped it, for the result text.
    private enum Stage {
        case unchanged
        case maybeRestarted
        case unregistered
    }

    private func developerInstallRefusal(_ stage: Stage) -> RepairOutcome? {
        do {
            if let install = try coordinator.developerPlist.inspect() {
                return .refusedDeveloperInstall(path: install.path, changed: stage != .unchanged)
            }
        } catch {
            let state: String
            switch stage {
            case .unchanged: state = "Nothing was changed."
            case .maybeRestarted: state = "The controller may have been restarted; nothing else was changed."
            case .unregistered: state = "The service was turned off to register it again, so no Cozy SOC service is registered now. Your data is kept. Choose Turn On once that path is a regular file or gone."
            }
            return .refusedDeveloperPlist("\(coordinator.paths.developerPlist) could not be checked: \(describe(error)). \(state)")
        }
        return nil
    }

    private func changedSinceStart(_ stage: Stage) -> RepairOutcome? {
        let status = coordinator.agent.status()
        if status != .enabled {
            return .changedMeanwhile(status)
        }
        return developerInstallRefusal(stage)
    }

    // MARK: Waiting for the bundled controller

    private enum Wait {
        /// The bundled executable, run by launchd, answered as the bundled
        /// version.
        case bundled
        /// Another process answered, which restarting or registering the
        /// service cannot displace.
        case other(String)
        case failed(String)
    }

    /// Polls until the bundled controller answers or `timeout` seconds pass on
    /// `coordinator.now`, which counts the time each status call takes. An
    /// answer from an older bundled build, as launchd restarts it, is waited
    /// out; an answer from any other executable, or from one launchd did not
    /// start, ends the wait.
    private func waitForBundled(_ version: String, timeout: Double) async -> Wait {
        let deadline = coordinator.now() + timeout
        var last: String?
        var suspect: Suspect?
        while true {
            // Always one status call; after that, none once the time is up,
            // even after a sleep that overran it, as while the Mac slept.
            if let last, coordinator.now() >= deadline {
                // Named only if it is still there now: the service's own
                // controller may have answered just before it exited.
                if let suspect, processes.describe(pid: suspect.pid) != nil {
                    return .other(suspect.message)
                }
                return .failed("within \(Int(timeout)) seconds: \(last)")
            }
            switch await probe(version) {
            case .bundled:
                return .bundled
            case .other(let detail):
                return .other(detail)
            case .notYet(let detail, let latestSuspect):
                last = detail
                suspect = latestSuspect
            }
            let remaining = deadline - coordinator.now()
            if remaining > 0 {
                await coordinator.sleeper.sleep(seconds: min(pollInterval, remaining))
            }
        }
    }

    private enum Probe {
        case bundled
        case other(String)
        /// `suspect` is what to report if the wait ends this way: a live
        /// process that is not the job's answered, while launchd reported no
        /// process for the job, as when the job exits at startup because
        /// that process holds the state directory.
        case notYet(String, suspect: Suspect? = nil)
    }

    /// A process that answered while launchd reported the job not running.
    private struct Suspect {
        var pid: Int32
        var message: String
    }

    /// One status call, and which process answered it. A process launchd did
    /// not start, or another executable, cannot be the service's controller.
    /// A process that is gone by the time it is inspected may be one launchd
    /// is replacing.
    private func probe(_ version: String) async -> Probe {
        let process: RunningProcess
        do {
            process = try await controller.answeringProcess()
        } catch {
            return .notYet(describe(error))
        }
        guard let description = processes.describe(pid: process.pid) else {
            return .notYet("the process that answered (\(process.pid)) could not be inspected")
        }
        let elsewhere = description.executablePath != expectedExecutable
            ? "Process \(process.pid), \(displayLine(description.executablePath)), answers on Cozy SOC's data directory, so the background service's controller cannot start. Quit that process, then choose Repair… again."
            : "Process \(process.pid), this app's controller started outside the background service, answers on Cozy SOC's data directory, so the background service's controller cannot start. Stop that process, for example in the Terminal window running it, then choose Repair… again."
        // Its parent alone does not tell: a process whose launcher exited is
        // reparented to launchd (process 1) too. The job's own process ID does.
        let jobPID: Int32
        switch await coordinator.launchd.runningState() {
        case .running(let pid):
            jobPID = pid
        case .notRunning:
            if description.parentPID != 1 {
                // Not started by launchd at all.
                return .other(elsewhere)
            }
            // Possibly the job's previous process on its way out; if it keeps
            // answering until the time is up, it is the one in the way.
            let detail = "launchd reports no running process for the service, while process \(process.pid) answers"
            guard processes.describe(pid: process.pid) != nil else {
                return .notYet(detail)
            }
            return .notYet(detail, suspect: Suspect(pid: process.pid, message: elsewhere))
        case .unknown:
            // Without launchd's answer nothing is known about who answered.
            return .notYet("launchd's report on the service could not be read, while process \(process.pid) answers")
        }
        if jobPID == process.pid {
            if description.executablePath != expectedExecutable {
                // The registration runs another copy of the app's controller,
                // which registering from this copy replaces.
                return .notYet("launchd runs the controller from \(displayLine(description.executablePath)), not from this copy of Cozy SOC")
            }
            if ControllerVersionSync.same(process.version, version) {
                return .bundled
            }
            return .notYet("the controller still reports \(process.version)")
        }
        // Not the job's process. It may be the one launchd is replacing,
        // which has exited by now.
        guard processes.describe(pid: process.pid) != nil else {
            return .notYet("process \(process.pid) answered and has since exited")
        }
        return .other(elsewhere)
    }
}

/// Polls the running controller until it answers as a given version, for the
/// launch-time check. It counts attempts, not elapsed time.
struct ControllerVersionPoller: Sendable {
    var running: RunningController
    var sleeper: Sleeper
    var pollInterval: Double

    enum Answer: Equatable {
        case answered(String)
        case failed(String)
    }

    /// The old controller may still answer while it stops, and nothing
    /// answers while launchd waits out its throttle interval.
    func wait(for version: String, timeout: Double) async -> Answer {
        var last = "no answer"
        let total = max(1, Int((timeout / pollInterval).rounded(.up)))
        for attempt in 0...total {
            do {
                let answered = try await running.runningVersion()
                if ControllerVersionSync.same(answered, version) {
                    return .answered(answered)
                }
                last = ControllerVersion.isVersionToken(answered)
                    ? "the controller still reports \(answered)"
                    : "the controller reported an unreadable version"
            } catch {
                last = describe(error)
            }
            if attempt < total {
                await sleeper.sleep(seconds: pollInterval)
            }
        }
        return .failed("after \(Int(timeout)) seconds: \(last)")
    }
}

public extension RepairOutcome {
    /// Title and body for the dialog that reports the outcome. A controller
    /// that answers is service health, not network coverage.
    var dialog: (title: String, message: String) {
        switch self {
        case .refusedLocation:
            return ("Move Cozy SOC to Applications", AppLocation.moveExplanation + " Nothing was changed.")
        case .notOn(let status):
            return Self.statusDialog(status, prefix: "Nothing was changed.")
        case .changedMeanwhile(let status):
            return Self.statusDialog(status, prefix: "The background service changed while Cozy SOC was repairing it, so the repair stopped.")
        case .refusedDeveloperInstall(let path, let changed):
            return ("Developer service installed", "A developer service with the same label is installed at \(path), so the controller launchd runs may not be this app's. \(changed ? "The repair stopped; the app's service may have been restarted or turned off." : "Nothing was changed.") Remove it with `cozysoc service uninstall`, then choose Turn On.")
        case .refusedDeveloperPlist(let reason):
            return ("Developer service could not be checked", reason)
        case .damagedApp(let reason):
            return ("This copy of Cozy SOC is damaged", "\(reason) Nothing was changed. Download Cozy SOC again from its GitHub Releases page and replace the app in Applications.")
        case .otherController(let detail, let reregistered):
            return ("Another controller is running", detail + (reregistered ? " The background service is registered again and starts once that process stops." : " The background service was not registered again."))
        case .healthy(let version):
            return ("Nothing to repair", "The background service is on and launchd runs this app's controller, which answers as \(version). Nothing was changed. A running service is not network coverage.")
        case .restarted(let version):
            return ("Background service repaired", "launchd restarted the controller and it now answers as \(version). Your data is kept. A running service is not network coverage.")
        case .reregistered(let version):
            return ("Background service repaired", "The service was registered again and its controller now answers as \(version). Your data is kept. A running service is not network coverage.")
        case .needsApproval:
            return ("Approve Cozy SOC in Login Items", "The background service is registered, but macOS needs your approval before it runs. Open Login Items Settings and allow Cozy SOC. Your data is kept.")
        case .failed(let step, let detail, let remaining):
            let what: String
            switch step {
            case .unregister: what = "The service could not be turned off to register it again"
            case .register: what = "The service could not be registered again"
            case .confirm: what = "The repair did not bring the controller back"
            }
            return ("Background service not repaired", "\(what): \(detail) \(remaining)")
        }
    }

    private static func statusDialog(_ status: BackgroundServiceStatus, prefix: String) -> (title: String, message: String) {
        switch status {
        case .requiresApproval:
            return ("Approve Cozy SOC in Login Items", "\(prefix) The background service waits for your approval. Open Login Items Settings and allow Cozy SOC.")
        case .unknown:
            return ("Background service status unknown", "\(prefix) macOS reports a status this version of Cozy SOC does not know. Check Cozy SOC in System Settings > General > Login Items.")
        case .enabled, .notRegistered, .notFound:
            return ("Background service is off", "\(prefix) There is no running service to repair. Choose Turn On.")
        }
    }

    /// Whether the dialog should offer Login Items Settings.
    var offersLoginItemsSettings: Bool {
        switch self {
        case .needsApproval, .notOn(.requiresApproval), .changedMeanwhile(.requiresApproval), .notOn(.unknown), .changedMeanwhile(.unknown):
            return true
        default:
            return false
        }
    }
}
