import AppKit
import CozySOCCore
import Sparkle

/// Sparkle's standard updater for Cozy SOC.app (ADR 0012 §4).
///
/// The Info.plist carries the feed, the EdDSA public key and the required
/// settings: a signed feed, verification before extraction, no system
/// profiling, and automatic checks off until the person agrees on first
/// launch. A developer build, or a build without a real key, does not start
/// the updater at all (`updaterAvailability`).
///
/// There is deliberately no updater delegate. Nothing hooks the install: the
/// background service stays registered throughout an update and is never
/// unregistered around it. When the new app next launches,
/// `ControllerVersionSync` restarts a controller that is still the old build.
@MainActor
final class AppUpdater: NSObject, SPUStandardUserDriverDelegate {
    let availability: UpdaterAvailability
    private var controller: SPUStandardUpdaterController?

    init(bundle: Bundle) {
        availability = updaterAvailability(infoDictionary: bundle.infoDictionary)
        super.init()
        if availability == .available {
            // Starting the updater makes no network request by itself: with
            // SUEnableAutomaticChecks unset, Sparkle first asks whether to
            // check automatically, and checks only on a yes or by hand.
            controller = SPUStandardUpdaterController(startingUpdater: true, updaterDelegate: nil, userDriverDelegate: self)
        }
    }

    /// The menu item, enabled only while Sparkle can check.
    func menuItem() -> NSMenuItem {
        let item = NSMenuItem(title: "Check for Updates…", action: nil, keyEquivalent: "")
        if let controller {
            item.target = controller
            item.action = #selector(SPUStandardUpdaterController.checkForUpdates(_:))
            item.isEnabled = controller.updater.canCheckForUpdates
        } else {
            item.isEnabled = false
        }
        return item
    }

    /// Why updates are off in this build, for a note under the item.
    var unavailableReason: String? {
        if case .unavailable(let reason) = availability {
            return reason
        }
        return nil
    }

    // MARK: SPUStandardUserDriverDelegate

    // A menu-bar app has no Dock icon and is rarely frontmost, so an update
    // that Sparkle found on a scheduled check is shown with the app brought
    // forward rather than behind other windows.
    nonisolated var supportsGentleScheduledUpdateReminders: Bool { true }

    nonisolated func standardUserDriverWillHandleShowingUpdate(_ handleShowingUpdate: Bool, forUpdate update: SUAppcastItem, state: SPUUserUpdateState) {
        guard handleShowingUpdate else {
            return
        }
        Task { @MainActor in
            if #available(macOS 14, *) {
                NSApp.activate()
            } else {
                NSApp.activate(ignoringOtherApps: true)
            }
        }
    }
}
