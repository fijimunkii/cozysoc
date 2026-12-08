import AppKit
import CozySOCCore
import os

/// The menu-bar app of ADR 0012 §1. Launching it registers nothing: the
/// background service changes only when the person chooses Turn On, Turn Off,
/// Repair… or Uninstall…. At launch it only checks that a running controller is the
/// bundled build (ADR 0012 §4).
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private var statusItem: NSStatusItem?
    private let menu = NSMenu()
    private let bundled: BundledController?
    private let webSession: WebSession?
    private var gate = QuitGate()
    private var opening = false
    private var updater: AppUpdater?
    private let log = Logger(subsystem: ServiceIdentity.appBundleIdentifier, category: "update")

    override init() {
        bundled = BundledController(bundle: Bundle.main)
        webSession = bundled.map { WebSession(executable: $0.executable, uiDirectory: $0.uiDirectory) }
        super.init()
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        if let button = item.button {
            if let image = NSImage(systemSymbolName: "shield.lefthalf.filled", accessibilityDescription: "Cozy SOC") {
                image.isTemplate = true
                button.image = image
            } else {
                button.title = "Cozy SOC"
            }
            button.toolTip = "Cozy SOC"
        }
        menu.delegate = self
        menu.autoenablesItems = false
        item.menu = menu
        statusItem = item

        updater = AppUpdater(bundle: Bundle.main)
        if let reason = updater?.unavailableReason {
            log.info("updater not started: \(reason, privacy: .public)")
        }
        if let sync = bundled?.versionSync {
            // In the background: it waits for the controller to answer and,
            // after a restart, for the bundled build to answer.
            Task { @MainActor in
                let outcome = await sync.run()
                log.notice("\(outcome.logMessage, privacy: .public)")
            }
        }
    }

    /// Quit, logout, restart and shutdown wait for a running service step,
    /// for at most `QuitGate.stepBound` seconds, and never for a dialog.
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        switch gate.requestTermination() {
        case .now:
            return .terminateNow
        case .later(let id):
            Task { @MainActor in
                try? await Task.sleep(nanoseconds: UInt64(QuitGate.stepBound * 1_000_000_000))
                if gate.boundElapsed(id: id) {
                    NSApp.reply(toApplicationShouldTerminate: true)
                }
            }
            return .terminateLater
        }
    }

    func applicationWillTerminate(_ notification: Notification) {
        // Quitting stops only the web process; the controller keeps running
        // under launchd.
        webSession?.stop()
    }

    // MARK: Menu

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()

        let open = item("Open Cozy SOC", #selector(openWeb(_:)))
        open.isEnabled = bundled != nil && !opening
        menu.addItem(open)
        menu.addItem(.separator())

        if let bundled {
            let installPresent = (try? bundled.coordinator.developerPlist.inspect()) != nil
            let model = serviceMenuModel(
                status: bundled.coordinator.agent.status(),
                developerInstallPresent: installPresent,
                mustMoveToApplications: bundled.coordinator.mustMoveToApplications
            )
            menu.addItem(disabled(model.title))
            for note in model.notes {
                menu.addItem(disabled(note, indent: 1))
            }
            if let busy = gate.operation {
                menu.addItem(disabled(busy.menuLabel, indent: 1))
            } else {
                for action in model.actions {
                    let entry = item(action.menuTitle, #selector(serviceAction(_:)))
                    entry.representedObject = ServiceActionBox(action)
                    entry.indentationLevel = 1
                    menu.addItem(entry)
                }
            }
        } else {
            menu.addItem(disabled("Background service: unavailable"))
            menu.addItem(disabled("Run Cozy SOC from its app bundle to manage the service.", indent: 1))
        }
        menu.addItem(.separator())

        if let updater {
            menu.addItem(updater.menuItem())
            if let reason = updater.unavailableReason {
                menu.addItem(disabled(reason, indent: 1))
            }
        }

        let uninstall = item("Uninstall…", #selector(uninstall(_:)))
        uninstall.isEnabled = bundled != nil && gate.operation == nil
        menu.addItem(uninstall)
        menu.addItem(.separator())
        menu.addItem(item("Quit Cozy SOC", #selector(quit(_:)), key: "q"))
    }

    private func item(_ title: String, _ action: Selector, key: String = "") -> NSMenuItem {
        let entry = NSMenuItem(title: title, action: action, keyEquivalent: key)
        entry.target = self
        return entry
    }

    private func disabled(_ title: String, indent: Int = 0) -> NSMenuItem {
        let entry = NSMenuItem(title: title, action: nil, keyEquivalent: "")
        entry.isEnabled = false
        entry.indentationLevel = indent
        return entry
    }

    // MARK: Open Cozy SOC

    @objc private func openWeb(_ sender: Any?) {
        guard let webSession, !opening else {
            return
        }
        opening = true
        Task { @MainActor in
            defer { opening = false }
            do {
                let url = try await webSession.urlToOpen()
                if !NSWorkspace.shared.open(url) {
                    show("Could not open your browser", "macOS did not open the local Cozy SOC page.")
                }
            } catch {
                show("Cozy SOC could not open", "\(describe(error)). The background service, if it is on, is not affected.")
            }
        }
    }

    // MARK: Background service

    @objc private func serviceAction(_ sender: NSMenuItem) {
        guard let action = (sender.representedObject as? ServiceActionBox)?.action, let bundled else {
            return
        }
        switch action {
        case .openLoginItemsSettings:
            SMAppServiceRegistration.openLoginItemsSettings()
        case .turnOn:
            run(.turningOn, step: {
                await bundled.coordinator.turnOn { install in
                    await self.confirmReplacement(install, prompt: bundled.coordinator.replacementPrompt(for: install))
                }
            }, report: { outcome in
                let dialog = outcome.dialog
                if case .registered(.requiresApproval, _) = outcome {
                    if self.ask(dialog.title, dialog.message, confirm: "Open Login Items Settings") {
                        SMAppServiceRegistration.openLoginItemsSettings()
                    }
                } else {
                    self.show(dialog.title, dialog.message)
                }
            })
        case .repair:
            guard ask("Repair the background service?", "Cozy SOC checks that the controller answers as the version in this app. If it does not, launchd restarts it, and if that does not help, the service is registered again. Checks in progress may stop. Your data is kept.", confirm: "Repair") else {
                return
            }
            run(.repairing, step: {
                await bundled.repair.run()
            }, report: { outcome in
                let dialog = outcome.dialog
                if outcome.offersLoginItemsSettings {
                    if self.ask(dialog.title, dialog.message, confirm: "Open Login Items Settings") {
                        SMAppServiceRegistration.openLoginItemsSettings()
                    }
                } else {
                    self.show(dialog.title, dialog.message)
                }
            })
        case .turnOff:
            guard ask("Turn off the background service?", "launchd stops the controller and does not start it at login. Your data is kept.", confirm: "Turn Off") else {
                return
            }
            run(.turningOff, step: {
                await bundled.coordinator.turnOff()
            }, report: { outcome in
                self.show(outcome.dialog.title, outcome.dialog.message)
            })
        }
    }

    /// Asked in the middle of Turn On, before anything has changed. A quit
    /// that arrives while the question is open ends the app at once.
    private func confirmReplacement(_ install: DeveloperInstall, prompt: String) -> Bool {
        guard gate.askPerson() else {
            return false
        }
        defer { gate.personAnswered() }
        return ask("Replace the developer service?", prompt, confirm: "Replace Developer Service", destructive: true)
    }

    // MARK: Uninstall

    @objc private func uninstall(_ sender: Any?) {
        guard let bundled, gate.operation == nil else {
            return
        }
        guard ask(
            "Uninstall Cozy SOC?",
            "This turns off the background service and confirms that launchd stopped the controller. Your data, logs, saved credentials and backups stay until you erase them.",
            confirm: "Uninstall", destructive: true
        ) else {
            return
        }
        run(.uninstalling, step: {
            await bundled.coordinator.uninstall()
        }, report: { report in
            self.showUninstallReport(report, bundleURL: Bundle.main.bundleURL)
        })
    }

    private func showUninstallReport(_ report: UninstallReport, bundleURL: URL) {
        let alert = NSAlert()
        alert.alertStyle = report.stopped ? .informational : .warning
        alert.messageText = report.headline
        alert.informativeText = report.paragraphs.joined(separator: "\n\n")
        alert.addButton(withTitle: "Done")
        var copyIndex: NSApplication.ModalResponse?
        if let command = report.eraseCommand {
            let field = NSTextField(wrappingLabelWithString: command)
            field.isSelectable = true
            field.font = .monospacedSystemFont(ofSize: NSFont.smallSystemFontSize, weight: .regular)
            field.frame = NSRect(x: 0, y: 0, width: 420, height: 60)
            alert.accessoryView = field
            alert.addButton(withTitle: "Copy Erase Command")
            copyIndex = .alertSecondButtonReturn
        }
        if report.stopped {
            alert.addButton(withTitle: "Show App in Finder")
        }
        activate()
        let response = alert.runModal()
        if let copyIndex, response == copyIndex, let command = report.eraseCommand {
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(command, forType: .string)
        } else if report.stopped, response != .alertFirstButtonReturn {
            NSWorkspace.shared.activateFileViewerSelecting([bundleURL])
        }
    }

    // MARK: Helpers

    /// Runs a service step, then shows its result. The step counts as running
    /// for `QuitGate`; the result dialog does not, so it never holds up a quit.
    /// If a quit arrived during the step, the app quits without the dialog.
    private func run<Outcome: Sendable>(
        _ operation: ServiceOperation,
        step: @escaping @MainActor () async -> Outcome,
        report: @escaping @MainActor (Outcome) -> Void
    ) {
        guard gate.operation == nil else {
            return
        }
        gate.begin(operation)
        Task { @MainActor in
            let outcome = await step()
            if gate.finish() {
                NSApp.reply(toApplicationShouldTerminate: true)
                return
            }
            report(outcome)
        }
    }

    private func show(_ title: String, _ message: String) {
        let alert = NSAlert()
        alert.messageText = title
        alert.informativeText = message
        activate()
        alert.runModal()
    }

    private func ask(_ title: String, _ message: String, confirm: String, destructive: Bool = false) -> Bool {
        let alert = NSAlert()
        alert.messageText = title
        alert.informativeText = message
        let button = alert.addButton(withTitle: confirm)
        button.hasDestructiveAction = destructive
        alert.addButton(withTitle: "Cancel")
        activate()
        return alert.runModal() == .alertFirstButtonReturn
    }

    private func activate() {
        if #available(macOS 14, *) {
            NSApp.activate()
        } else {
            NSApp.activate(ignoringOtherApps: true)
        }
    }

    @objc private func quit(_ sender: Any?) {
        NSApp.terminate(nil)
    }
}

/// NSMenuItem.representedObject needs an object.
final class ServiceActionBox: NSObject {
    let action: ServiceMenuAction
    init(_ action: ServiceMenuAction) {
        self.action = action
    }
}

/// The controller and paths inside Cozy SOC.app. Nil when the app is not
/// running from a bundle that nests the controller app, for example
/// `swift run`.
struct BundledController {
    let executable: String
    let uiDirectory: String?
    let coordinator: ServiceCoordinator
    /// The launch-time check that the running controller is this build. It
    /// reads the registration status and never changes it.
    let versionSync: ControllerVersionSync
    /// Repair…: restarts or registers again the service this app defines.
    let repair: ServiceRepair

    init?(bundle: Bundle) {
        // The controller is the main executable of its own nested app, which
        // must carry the controller's bundle identifier: that app holds the
        // Local Network grant the service needs.
        let controllerApp = bundle.bundleURL.appendingPathComponent(ServiceIdentity.controllerAppPath)
        let executable = bundle.bundleURL.appendingPathComponent(ServiceIdentity.controllerExecutablePath).path
        guard let nested = Bundle(url: controllerApp),
              nested.bundleIdentifier == ServiceIdentity.bundleIdentifier,
              nested.infoDictionary?["CFBundleExecutable"] as? String == "cozysoc",
              FileManager.default.isExecutableFile(atPath: executable)
        else {
            return nil
        }
        self.executable = executable
        let ui = bundle.bundleURL.appendingPathComponent("Contents/Resources/ui/dist").path
        var isDirectory: ObjCBool = false
        uiDirectory = FileManager.default.fileExists(atPath: ui, isDirectory: &isDirectory) && isDirectory.boolValue ? ui : nil
        let paths = ServicePaths(home: FileManager.default.homeDirectoryForCurrentUser.path)
        let mustMove = AppLocation.mustMoveToApplications(
            bundlePath: bundle.bundleURL.path,
            volumeIsReadOnly: (try? bundle.bundleURL.resourceValues(forKeys: [.volumeIsReadOnlyKey]))?.volumeIsReadOnly ?? false
        )
        coordinator = ServiceCoordinator(
            agent: SMAppServiceRegistration(),
            launchd: LaunchctlJob(),
            developerPlist: FileDeveloperPlistStore(path: paths.developerPlist),
            versionReader: BundledVersionReader(executable: executable),
            appVersion: AppVersion(infoDictionary: bundle.infoDictionary),
            paths: paths,
            controllerExecutable: executable,
            mustMoveToApplications: mustMove
        )
        versionSync = ControllerVersionSync(
            agent: SMAppServiceRegistration(),
            developerPlist: FileDeveloperPlistStore(path: paths.developerPlist),
            bundledVersion: BundledVersionReader(executable: executable),
            running: BundledControllerClient(executable: executable, stateDirectory: paths.stateDirectory),
            kickstarter: LaunchctlKickstarter(),
            mustMoveToApplications: mustMove
        )
        repair = ServiceRepair(
            coordinator: coordinator,
            controller: BundledControllerClient(executable: executable, stateDirectory: paths.stateDirectory),
            processes: DarwinProcessInspector(),
            kickstarter: LaunchctlKickstarter(),
            expectedExecutable: DarwinProcessInspector.resolved(executable)
        )
    }
}
