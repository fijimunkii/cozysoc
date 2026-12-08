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
    /// what to do instead.
    case notOn(BackgroundServiceStatus)
    /// A developer service with the same label is installed, so the running
    /// controller may not be this app's.
    case refusedDeveloperInstall(path: String)
    case refusedDeveloperPlist(String)
    /// The bundled controller is missing, unreadable or not this app's
    /// version, so registering it again would not help.
    case damagedApp(String)
    /// The controller already answers as the bundled version.
    case healthy(version: String)
    /// launchd restarted the job and the bundled version now answers.
    case restarted(version: String)
    /// The service was registered again and the bundled version now answers.
    case reregistered(version: String)
    /// The service was registered again and macOS needs approval before it
    /// runs.
    case reregisteredNeedsApproval
    case failed(step: RepairStep, detail: String, remaining: String)
}

/// **Repair…** (issue #28's repair criterion): brings a background service
/// that is on back to the one this copy of the app defines, without touching
/// data. In order, stopping at the first step that works:
///
/// 1. checks that this copy may manage the service, that no developer service
///    shares the label, and that the bundled controller reports this app's
///    version, as Turn On does;
/// 2. asks the running controller for its version: if it answers as the
///    bundled build, nothing is changed;
/// 3. `launchctl kickstart -k` restarts the job, and the bundled version must
///    answer;
/// 4. the agent is unregistered, launchd must confirm the job stopped, the
///    agent is registered again, and the bundled version must answer.
///
/// It never removes a developer service, never deletes data or credentials
/// and never runs anything but the bundled controller and `launchctl`.
public struct ServiceRepair: Sendable {
    public var coordinator: ServiceCoordinator
    public var running: RunningController
    public var kickstarter: ControllerKickstarter
    /// How long the running controller may take to answer before it counts as
    /// not answering.
    public var probeTimeout: Double
    /// How long the bundled version may take to answer after a restart or a
    /// new registration: launchd's 10-second `ThrottleInterval` plus startup.
    public var confirmTimeout: Double
    public var pollInterval: Double

    public init(
        coordinator: ServiceCoordinator,
        running: RunningController,
        kickstarter: ControllerKickstarter,
        probeTimeout: Double = 10,
        confirmTimeout: Double = 45,
        pollInterval: Double = 1
    ) {
        self.coordinator = coordinator
        self.running = running
        self.kickstarter = kickstarter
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
        do {
            if let install = try coordinator.developerPlist.inspect() {
                return .refusedDeveloperInstall(path: install.path)
            }
        } catch {
            return .refusedDeveloperPlist("\(coordinator.paths.developerPlist) could not be checked: \(describe(error)). Nothing was changed.")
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

        let poller = ControllerVersionPoller(running: running, sleeper: coordinator.sleeper, pollInterval: pollInterval)
        if case .answered = await poller.wait(for: bundled, timeout: probeTimeout) {
            return .healthy(version: bundled)
        }

        // launchd restarts the job from the registered definition. A failed
        // kickstart is not final: registering again may still work.
        if (try? await kickstarter.kickstart()) != nil,
           case .answered = await poller.wait(for: bundled, timeout: confirmTimeout) {
            return .restarted(version: bundled)
        }

        switch await coordinator.turnOff() {
        case .stopped:
            break
        case .unregisteredDeveloperInstallRemains(let path):
            return .failed(step: .unregister, detail: "A developer service appeared at \(path) while repairing.", remaining: "This app's service is off. Remove the developer service with `cozysoc service uninstall`, then choose Turn On. Your data is kept.")
        case .failed(let detail, let remaining):
            return .failed(step: .unregister, detail: detail, remaining: remaining + " Your data is kept.")
        }

        if case .failed(_, let detail, _) = await coordinator.register(replacing: nil) {
            return .failed(step: .register, detail: detail, remaining: "The service was turned off to register it again, so no Cozy SOC service is registered now. Your data is kept. Choose Turn On to try again, and check that Cozy SOC is allowed in System Settings > General > Login Items & Extensions.")
        }
        if coordinator.agent.status() == .requiresApproval {
            return .reregisteredNeedsApproval
        }
        switch await poller.wait(for: bundled, timeout: confirmTimeout) {
        case .answered:
            return .reregistered(version: bundled)
        case .failed(let detail):
            return .failed(step: .confirm, detail: "The service was registered again, but the controller did not answer as \(bundled) \(detail).", remaining: Self.reinstallAdvice)
        }
    }

    /// What to do when registering again did not help: the app itself may be
    /// damaged, and only a fresh copy replaces it.
    public static let reinstallAdvice = "Your data is kept. Download Cozy SOC again from its GitHub Releases page, replace the app in Applications, open it and choose Repair… again."
}

/// Polls the running controller until it answers as a given version.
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
        case .notOn(.requiresApproval):
            return ("Approve Cozy SOC in Login Items", "The background service is registered but waits for your approval. Open Login Items Settings and allow Cozy SOC. Nothing was changed.")
        case .notOn:
            return ("Background service is off", "There is no running service to repair. Choose Turn On. Nothing was changed.")
        case .refusedDeveloperInstall(let path):
            return ("Developer service installed", "A developer service with the same label is installed at \(path), so the controller launchd runs may not be this app's. Nothing was changed. Remove it with `cozysoc service uninstall`, then choose Turn On.")
        case .refusedDeveloperPlist(let reason):
            return ("Developer service could not be checked", reason)
        case .damagedApp(let reason):
            return ("This copy of Cozy SOC is damaged", "\(reason) Nothing was changed. Download Cozy SOC again from its GitHub Releases page and replace the app in Applications.")
        case .healthy(let version):
            return ("Nothing to repair", "The background service is on and its controller answers as \(version), the version in this app. Nothing was changed. A running service is not network coverage.")
        case .restarted(let version):
            return ("Background service repaired", "launchd restarted the controller and it now answers as \(version). Your data is kept. A running service is not network coverage.")
        case .reregistered(let version):
            return ("Background service repaired", "The service was registered again and its controller now answers as \(version). Your data is kept. A running service is not network coverage.")
        case .reregisteredNeedsApproval:
            return ("Approve Cozy SOC in Login Items", "The service was registered again, but macOS needs your approval before it runs. Open Login Items Settings and allow Cozy SOC. Your data is kept.")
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
}
