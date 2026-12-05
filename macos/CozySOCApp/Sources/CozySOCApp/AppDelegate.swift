import AppKit
import CozySOCCore

/// The menu-bar app of ADR 0012 §1. Launching it registers nothing: the
/// background service changes only when the person chooses Turn On, Turn Off
/// or Uninstall….
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private var statusItem: NSStatusItem?
    private let menu = NSMenu()
    private let bundled: BundledController?
    private let webSession: WebSession?
    private var busy: ServiceOperation?
    private var opening = false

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
    }

    /// Quit waits for a service change to finish, so the person always hears
    /// what state it left.
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        switch terminationDecision(during: busy) {
        case .allow:
            return .terminateNow
        case .refuse(let title, let message):
            show(title, message)
            return .terminateCancel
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
                translocated: bundled.coordinator.translocated
            )
            menu.addItem(disabled(model.title))
            for note in model.notes {
                menu.addItem(disabled(note, indent: 1))
            }
            if let busy {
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

        // PLACEHOLDER (ADR 0012 §4): "Check for Updates…" goes here once the
        // Sparkle updater is added. Sparkle is deliberately not part of this
        // build.

        let uninstall = item("Uninstall…", #selector(uninstall(_:)))
        uninstall.isEnabled = bundled != nil && busy == nil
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
            run(.turningOn) {
                let outcome = await bundled.coordinator.turnOn { install in
                    await self.confirmReplacement(install, prompt: bundled.coordinator.replacementPrompt(for: install))
                }
                let dialog = outcome.dialog
                if case .registered(.requiresApproval, _) = outcome {
                    if self.ask(dialog.title, dialog.message, confirm: "Open Login Items Settings") {
                        SMAppServiceRegistration.openLoginItemsSettings()
                    }
                } else {
                    self.show(dialog.title, dialog.message)
                }
            }
        case .turnOff:
            guard ask("Turn off the background service?", "launchd stops the controller and does not start it at login. Your data is kept.", confirm: "Turn Off") else {
                return
            }
            run(.turningOff) {
                let dialog = await bundled.coordinator.turnOff().dialog
                self.show(dialog.title, dialog.message)
            }
        }
    }

    private func confirmReplacement(_ install: DeveloperInstall, prompt: String) -> Bool {
        ask("Replace the developer service?", prompt, confirm: "Replace Developer Service", destructive: true)
    }

    // MARK: Uninstall

    @objc private func uninstall(_ sender: Any?) {
        guard let bundled, busy == nil else {
            return
        }
        guard ask(
            "Uninstall Cozy SOC?",
            "This turns off the background service and confirms that launchd stopped the controller. Your data, logs, saved credentials and backups stay until you erase them.",
            confirm: "Uninstall", destructive: true
        ) else {
            return
        }
        run(.uninstalling) {
            let report = await bundled.coordinator.uninstall()
            self.showUninstallReport(report, bundleURL: Bundle.main.bundleURL)
        }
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

    private func run(_ operation: ServiceOperation, _ work: @escaping @MainActor () async -> Void) {
        guard busy == nil else {
            return
        }
        busy = operation
        Task { @MainActor in
            await work()
            busy = nil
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
/// running from a bundle that contains `cozysoc`, for example `swift run`.
struct BundledController {
    let executable: String
    let uiDirectory: String?
    let coordinator: ServiceCoordinator

    init?(bundle: Bundle) {
        guard let executable = bundle.url(forAuxiliaryExecutable: "cozysoc")?.path,
              FileManager.default.isExecutableFile(atPath: executable)
        else {
            return nil
        }
        self.executable = executable
        let ui = bundle.bundleURL.appendingPathComponent("Contents/Resources/ui/dist").path
        var isDirectory: ObjCBool = false
        uiDirectory = FileManager.default.fileExists(atPath: ui, isDirectory: &isDirectory) && isDirectory.boolValue ? ui : nil
        let paths = ServicePaths(home: FileManager.default.homeDirectoryForCurrentUser.path)
        coordinator = ServiceCoordinator(
            agent: SMAppServiceRegistration(),
            launchd: LaunchctlJob(),
            developerPlist: FileDeveloperPlistStore(path: paths.developerPlist),
            versionReader: BundledVersionReader(executable: executable),
            appVersion: AppVersion(infoDictionary: bundle.infoDictionary),
            paths: paths,
            controllerExecutable: executable,
            translocated: AppLocation.isTranslocated(bundlePath: bundle.bundleURL.path)
        )
    }
}
