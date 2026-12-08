import Foundation

/// A step of moving from a developer install to the app's registration.
public enum MigrationStep: Sendable, Equatable {
    case bootout
    case confirmStopped
    case removePlist
    case register
}

public enum TurnOnOutcome: Sendable, Equatable {
    /// Registered; `status` is `.enabled` or `.requiresApproval`.
    case registered(status: BackgroundServiceStatus, replacedDeveloperInstall: Bool)
    case refusedVersion(String)
    /// The app runs from a translocated copy, a mounted volume or a read-only
    /// volume; see `AppLocation`.
    case refusedLocation
    /// The person chose not to replace the developer install.
    case declined
    /// Something other than a regular file is at the developer plist path.
    case refusedDeveloperPlist(String)
    /// launchd already runs a job with the label that neither this app nor a
    /// developer plist accounts for.
    case refusedUnknownJob
    /// A step failed. `remaining` says what state is left.
    case failed(step: MigrationStep, detail: String, remaining: String)
}

public enum TurnOffOutcome: Sendable, Equatable {
    case stopped
    /// The app's registration is gone, but a developer service with the same
    /// label is still installed, so launchd's view of the label cannot confirm
    /// anything about the app's controller.
    case unregisteredDeveloperInstallRemains(path: String)
    case failed(detail: String, remaining: String)
}

/// The result of Uninstall…, as text for the dialog.
public struct UninstallReport: Sendable, Equatable {
    /// True when no Cozy SOC service is registered or running for this user.
    public var stopped: Bool
    public var headline: String
    public var paragraphs: [String]
    /// The exact erase command the person may run themselves. Offered only
    /// once nothing is registered, since `erase-data` refuses otherwise.
    public var eraseCommand: String?
}

/// Turns the app's background service on or off and uninstalls it. Every
/// system interaction goes through the protocols in SystemInterfaces.swift.
public struct ServiceCoordinator: Sendable {
    public var agent: AgentRegistration
    public var launchd: LaunchdJob
    public var developerPlist: DeveloperPlistStore
    public var versionReader: ControllerVersionReader
    public var appVersion: AppVersion
    public var paths: ServicePaths
    /// The absolute path of the bundled `cozysoc`, for the erase command.
    public var controllerExecutable: String
    /// `AppLocation.mustMoveToApplications` for the running bundle.
    public var mustMoveToApplications: Bool
    public var sleeper: Sleeper
    public var stopTimeout: Double
    public var pollInterval: Double
    /// After a developer install is replaced, how long and how often to retry
    /// a registration that macOS refuses (`isRegistrationRefusal`).
    public var registrationRetryTimeout: Double
    public var registrationRetryInterval: Double
    /// Seconds on a monotonic clock that keeps counting while the Mac sleeps
    /// and is not derived from the wall clock (`mach_continuous_time`), so the
    /// retry bound is real time.
    public var now: @Sendable () -> Double

    public init(
        agent: AgentRegistration,
        launchd: LaunchdJob,
        developerPlist: DeveloperPlistStore,
        versionReader: ControllerVersionReader,
        appVersion: AppVersion,
        paths: ServicePaths,
        controllerExecutable: String,
        mustMoveToApplications: Bool = false,
        sleeper: Sleeper = TaskSleeper(),
        stopTimeout: Double = 30,
        pollInterval: Double = 0.2,
        registrationRetryTimeout: Double = 90,
        registrationRetryInterval: Double = 5,
        now: @escaping @Sendable () -> Double = { Double(clock_gettime_nsec_np(CLOCK_MONOTONIC_RAW)) / 1_000_000_000 }
    ) {
        self.agent = agent
        self.launchd = launchd
        self.developerPlist = developerPlist
        self.versionReader = versionReader
        self.appVersion = appVersion
        self.paths = paths
        self.controllerExecutable = controllerExecutable
        self.mustMoveToApplications = mustMoveToApplications
        self.sleeper = sleeper
        self.stopTimeout = stopTimeout
        self.pollInterval = pollInterval
        self.registrationRetryTimeout = registrationRetryTimeout
        self.registrationRetryInterval = registrationRetryInterval
        self.now = now
    }

    // MARK: Turn On

    /// The question asked before a developer install is replaced.
    public func replacementPrompt(for install: DeveloperInstall) -> String {
        var text = "A developer Cozy SOC service is installed at \(install.path). Turning on the app's service stops it, removes that definition and registers the controller inside this app instead."
        if let dir = install.stateDirectory, dir != paths.stateDirectory {
            text += " The developer service uses the state directory \(displayLine(dir)); the app's service uses \(paths.stateDirectory), so it starts without that directory's devices and settings."
        } else {
            text += " The app's service keeps using \(paths.stateDirectory)."
        }
        text += " Integration credentials saved by the developer build may not be readable by this app, so you may need to enter them again."
        if install.loginItemSwitchedOff {
            text += " Login Items shows the developer service as switched off. macOS may refuse the app's service for about a minute after the developer service is removed, so Cozy SOC keeps trying for up to \(Int(registrationRetryTimeout)) seconds; no Cozy SOC service runs in that time."
        }
        return text
    }

    /// Registers the agent only on the person's request (ADR 0012 §2), after
    /// the version check and, when a developer install exists, after asking.
    public func turnOn(confirmReplacement: @Sendable (DeveloperInstall) async -> Bool) async -> TurnOnOutcome {
        if mustMoveToApplications {
            return .refusedLocation
        }
        let versionOutput: String
        do {
            versionOutput = try await versionReader.versionOutput()
        } catch {
            return .refusedVersion("The bundled controller's version could not be read: \(describe(error)). Nothing was registered.")
        }
        if case .mismatch(let reason) = checkVersions(app: appVersion, controllerOutput: versionOutput) {
            return .refusedVersion(reason + " Nothing was registered.")
        }

        let install: DeveloperInstall?
        do {
            install = try developerPlist.inspect()
        } catch {
            return .refusedDeveloperPlist("\(paths.developerPlist) could not be checked: \(describe(error)). Nothing was changed.")
        }

        if let install {
            guard await confirmReplacement(install) else {
                return .declined
            }
            if let failure = await replaceDeveloperInstall(install) {
                return failure
            }
        } else {
            do {
                if try await launchd.isLoaded() && agent.status() != .enabled {
                    return .refusedUnknownJob
                }
            } catch {
                return .failed(step: .register, detail: "launchd could not be asked about \(ServiceIdentity.label): \(describe(error))", remaining: "Nothing was changed.")
            }
        }

        if let failure = await register(replacing: install) {
            return failure
        }
        let status = agent.status()
        return .registered(status: status == .requiresApproval ? .requiresApproval : .enabled, replacedDeveloperInstall: install != nil)
    }

    /// Registers the agent. Right after a developer install was replaced,
    /// macOS can refuse the agent while it still remembers the removed
    /// developer item (see `isRegistrationRefusal`), so that refusal is
    /// retried every `registrationRetryInterval` seconds until
    /// `registrationRetryTimeout` seconds have passed on `now`, which counts
    /// time asleep too. Other errors are not retried. A failed call is not
    /// reported as a failure when the agent turns out to be registered, as when
    /// another copy of the app registered it meanwhile.
    private func register(replacing install: DeveloperInstall?) async -> TurnOnOutcome? {
        let start = now()
        let deadline = start + registrationRetryTimeout
        while true {
            do {
                try agent.register()
                return nil
            } catch {
                if isRegisteredAnyway() {
                    return nil
                }
                let refused = isRegistrationRefusal(error)
                if install != nil, refused, registrationRetryInterval > 0, now() + registrationRetryInterval <= deadline {
                    await sleeper.sleep(seconds: registrationRetryInterval)
                    if now() <= deadline {
                        continue
                    }
                    // Woke past the deadline: no further attempt, but the
                    // agent may have been registered meanwhile.
                    if isRegisteredAnyway() {
                        return nil
                    }
                }
                return .failed(step: .register, detail: describe(error), remaining: registrationFailureRemaining(replaced: install, refused: refused, waited: now() - start))
            }
        }
    }

    private func isRegisteredAnyway() -> Bool {
        switch agent.status() {
        case .enabled, .requiresApproval:
            return true
        case .notRegistered, .notFound, .unknown:
            return false
        }
    }

    private func registrationFailureRemaining(replaced install: DeveloperInstall?, refused: Bool, waited: Double) -> String {
        let checkLoginItems = "check in System Settings > General > Login Items & Extensions that Cozy SOC is allowed"
        guard let install else {
            return refused
                ? "macOS refused the registration, so no Cozy SOC service is registered. If a developer service was removed in the last minute, wait a minute and choose Turn On again; otherwise \(checkLoginItems)."
                : "No Cozy SOC service is registered."
        }
        // The developer service's own state directory, which a reinstall must
        // name again to keep its devices and settings. A directory is named,
        // and put in a command to paste, only when it shows exactly as one
        // printable line; otherwise the text says which directory it means.
        let dataDirectory = install.stateDirectory ?? paths.stateDirectory
        let shownExactly = displayLine(dataDirectory, limit: Self.pathDisplayLimit) == dataDirectory
        let kept = shownExactly
            ? "Your data in \(dataDirectory) is unchanged."
            : "Your data in the developer service's state directory is unchanged."
        let reinstallHint: String
        if let dir = install.stateDirectory, dir != paths.stateDirectory {
            let command = "cozysoc service install --state-dir " + shellQuote(dir)
            if shownExactly, displayLine(command, limit: Self.pathDisplayLimit) == command {
                reinstallHint = "reinstall the developer service with `\(command)`."
            } else {
                reinstallHint = "reinstall the developer service with `cozysoc service install --state-dir` followed by that directory."
            }
        } else {
            reinstallHint = "reinstall the developer service with `cozysoc service install`."
        }
        if refused {
            return "The developer service was stopped and its definition removed, but macOS kept refusing to register the app's service for \(Int(waited.rounded())) seconds, so no Cozy SOC service is registered now. \(kept) macOS can refuse for about a minute after a developer service is removed, especially one switched off in Login Items: wait a minute and choose Turn On again, and \(checkLoginItems). Or \(reinstallHint)"
        }
        return "The developer service was stopped and its definition removed, so no Cozy SOC service is registered now. \(kept) Turn the service on again, or \(reinstallHint)"
    }

    private func replaceDeveloperInstall(_ install: DeveloperInstall) async -> TurnOnOutcome? {
        do {
            try await launchd.bootout()
        } catch {
            return .failed(step: .bootout, detail: describe(error), remaining: "The developer service may be stopping, or may still be registered from \(install.path). Its definition is still there, and nothing was registered by this app.")
        }
        switch await waitUntilUnloaded() {
        case .unloaded:
            break
        case .stillLoaded:
            return .failed(step: .confirmStopped, detail: "launchd did not confirm within \(Int(stopTimeout)) seconds that the developer service stopped.", remaining: "The developer service may be stopping or may still be registered. Its definition is still at \(install.path), and nothing was registered by this app.")
        case .queryFailed(let detail):
            return .failed(step: .confirmStopped, detail: detail, remaining: "The developer service may be stopping or may still be registered. Its definition is still at \(install.path), and nothing was registered by this app.")
        }
        do {
            try developerPlist.remove()
        } catch {
            return .failed(step: .removePlist, detail: describe(error), remaining: "The developer service is stopped, but its definition is still at \(install.path), so launchd starts it again at your next login. Nothing was registered by this app. Run `cozysoc service uninstall` or remove that file, then turn the service on again.")
        }
        return nil
    }

    // MARK: Turn Off

    public func turnOff() async -> TurnOffOutcome {
        do {
            try await agent.unregister()
        } catch {
            return .failed(detail: describe(error), remaining: "The service is still registered. Try again, or turn Cozy SOC off in System Settings > General > Login Items.")
        }
        return await confirmStopped(unregistered: true)
    }

    /// Confirms that nothing runs under the label. `unregistered` says whether
    /// this call follows an unregister, which the messages must not claim when
    /// the app's agent was not registered to begin with. Repair… calls it
    /// after its own unregister.
    func confirmStopped(unregistered: Bool) async -> TurnOffOutcome {
        let before = unregistered
            ? "The app's registration was removed"
            : "This app's background service was not registered"
        let install: DeveloperInstall?
        do {
            install = try developerPlist.inspect()
        } catch {
            return .failed(detail: "\(paths.developerPlist) could not be checked: \(describe(error))", remaining: "\(before), but whether a developer service with the same label is installed is unknown.")
        }
        if let install {
            return .unregisteredDeveloperInstallRemains(path: install.path)
        }
        switch await waitUntilUnloaded() {
        case .unloaded:
            return .stopped
        case .stillLoaded:
            let what = unregistered ? "that the controller stopped" : "that no job named \(ServiceIdentity.label) is running"
            return .failed(detail: "launchd did not confirm within \(Int(stopTimeout)) seconds \(what).", remaining: unregistered
                ? "\(before), but the controller may still be running."
                : "\(before), but launchd still reports a job with its label, which something else registered. Check it with `cozysoc service status` from a developer bundle.")
        case .queryFailed(let detail):
            return .failed(detail: detail, remaining: "\(before), but whether a controller is running is unknown.")
        }
    }

    // MARK: Uninstall

    /// ADR 0012 §6: unregister, confirm the controller stopped, say what stays,
    /// offer the explicit erase, then the Trash.
    public func uninstall() async -> UninstallReport {
        let status = agent.status()
        let outcome: TurnOffOutcome
        switch status {
        case .enabled, .requiresApproval, .unknown:
            outcome = await turnOff()
        case .notRegistered, .notFound:
            outcome = await confirmStopped(unregistered: false)
        }

        let kept = [
            "Controller data and settings: \(paths.stateDirectory)",
            "Logs: \(paths.logDirectory)",
            "Integration credentials saved in your login keychain",
            "Backups you saved, wherever you saved them",
        ]
        let keptText = "Uninstall removes only the background service. These stay on this Mac:\n" + kept.map { "• " + $0 }.joined(separator: "\n")
        let trash = "Then quit Cozy SOC and drag it from Applications to the Trash. Moving it to the Trash without uninstalling first leaves a background item whose program is gone; remove it in System Settings > General > Login Items."

        switch outcome {
        case .stopped where mustMoveToApplications:
            // The bundled cozysoc path is a temporary copy or volume that goes away, so
            // no erase command can name it.
            return UninstallReport(
                stopped: true,
                headline: "The Cozy SOC background service is off and launchd has stopped the controller.",
                paragraphs: [
                    keptText,
                    "To delete the controller's data as well, \(AppLocation.moveExplanation) Then choose Uninstall… again for the erase command.",
                    trash,
                ],
                eraseCommand: nil
            )
        case .stopped:
            let command = "\(shellQuote(controllerExecutable)) service erase-data --state-dir \(shellQuote(paths.stateDirectory))"
            return UninstallReport(
                stopped: true,
                headline: "The Cozy SOC background service is off and launchd has stopped the controller.",
                paragraphs: [
                    keptText,
                    "To delete the controller's data as well, run the command below in Terminal before you move the app to the Trash. It lists what it deletes and refuses if integration credentials are still saved; its output says how to remove them. Adding --logs also deletes the service logs.",
                    trash,
                ],
                eraseCommand: command
            )
        case .unregisteredDeveloperInstallRemains(let path):
            return UninstallReport(
                stopped: false,
                headline: "This app's background service is off, but a developer Cozy SOC service is still installed.",
                paragraphs: [
                    "Its definition is at \(path). Remove it with `cozysoc service uninstall` from the developer bundle. Data can be erased only once no service is registered.",
                    keptText,
                    trash,
                ],
                eraseCommand: nil
            )
        case .failed(let detail, let remaining):
            return UninstallReport(
                stopped: false,
                headline: "Cozy SOC could not confirm that the background service stopped.",
                paragraphs: [
                    "\(detail) \(remaining)",
                    "Do not move the app to the Trash yet. Try Uninstall… again.",
                    keptText,
                ],
                eraseCommand: nil
            )
        }
    }

    /// Long enough for any path macOS accepts (`PATH_MAX` bytes), with every
    /// character quoted as `'\''`, and the command around it.
    static let pathDisplayLimit = 4 * 1024 + 64

    // MARK: Polling

    private enum UnloadWait {
        case unloaded
        case stillLoaded
        case queryFailed(String)
    }

    /// Waits up to `stopTimeout` seconds on `now`, which counts time asleep,
    /// so a Mac that sleeps through the wait does not extend it. After a wait
    /// it asks launchd once more, so the answer is what launchd reports now.
    private func waitUntilUnloaded() async -> UnloadWait {
        let deadline = now() + stopTimeout
        while true {
            do {
                if try await !launchd.isLoaded() {
                    return .unloaded
                }
            } catch {
                return .queryFailed("launchd could not be asked about \(ServiceIdentity.label): \(describe(error))")
            }
            let remaining = deadline - now()
            if remaining <= 0 {
                return .stillLoaded
            }
            await sleeper.sleep(seconds: min(pollInterval, remaining))
        }
    }
}

public extension TurnOnOutcome {
    /// Title and body for the dialog that reports the outcome.
    var dialog: (title: String, message: String) {
        switch self {
        case .registered(.requiresApproval, let replaced):
            return ("Approve Cozy SOC in Login Items", "The background service is registered, but macOS needs your approval before it runs. Open Login Items Settings and allow Cozy SOC." + (replaced ? Self.credentialsNote : ""))
        case .registered(_, let replaced):
            return ("Background service is on", "launchd starts the controller when you log in and restarts it if it exits, whether or not this menu is open. A running service is not network coverage." + (replaced ? Self.credentialsNote : ""))
        case .refusedVersion(let reason):
            return ("Versions do not match", reason)
        case .refusedLocation:
            return ("Move Cozy SOC to Applications", AppLocation.moveExplanation + " Nothing was registered.")
        case .declined:
            return ("Nothing was changed", "The developer service is still installed, as it was.")
        case .refusedDeveloperPlist(let reason):
            return ("Developer service could not be checked", reason)
        case .refusedUnknownJob:
            return ("Another service is running", "launchd already runs a job named \(ServiceIdentity.label) that neither this app nor ~/Library/LaunchAgents accounts for. Nothing was changed. Run `cozysoc service status` from a developer bundle to find it.")
        case .failed(let step, let detail, let remaining):
            let what: String
            switch step {
            case .bootout: what = "The developer service could not be stopped"
            case .confirmStopped: what = "The developer service did not confirm that it stopped"
            case .removePlist: what = "The developer service's definition could not be removed"
            case .register: what = "The background service could not be registered"
            }
            return ("Background service is not on", "\(what): \(detail) \(remaining)")
        }
    }

    private static let credentialsNote = " The developer service was replaced. Integration credentials it saved may not be readable by this app; if an integration reports a missing credential, enter it again."
}

public extension TurnOffOutcome {
    var dialog: (title: String, message: String) {
        switch self {
        case .stopped:
            return ("Background service is off", "launchd has stopped the controller and will not start it at login. Your data is kept.")
        case .unregisteredDeveloperInstallRemains(let path):
            return ("Developer service still installed", "This app's service is off, but a developer service with the same label is installed at \(path). Remove it with `cozysoc service uninstall`.")
        case .failed(let detail, let remaining):
            return ("Background service may still be running", "\(detail) \(remaining)")
        }
    }
}
