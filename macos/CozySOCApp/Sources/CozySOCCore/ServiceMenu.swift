import Foundation

/// The app's own view of `SMAppService.Status`, so the menu logic is testable
/// without ServiceManagement.
public enum BackgroundServiceStatus: Sendable, Equatable {
    case enabled
    case notRegistered
    case requiresApproval
    case notFound
    /// A status this build does not know, from a later macOS.
    case unknown
}

public enum ServiceMenuAction: Sendable, Equatable {
    case turnOn
    case turnOff
    case repair
    case openLoginItemsSettings
}

/// What the "Background service" part of the menu shows.
public struct ServiceMenuModel: Sendable, Equatable {
    public var title: String
    /// Disabled explanatory lines shown under the title.
    public var notes: [String]
    public var actions: [ServiceMenuAction]

    public init(title: String, notes: [String] = [], actions: [ServiceMenuAction]) {
        self.title = title
        self.notes = notes
        self.actions = actions
    }
}

/// Maps the registration status, and whether a developer LaunchAgent plist is
/// present, to the menu. It describes service registration only: a service
/// that is on is not evidence of network coverage. An app that must first be
/// moved to Applications offers no Turn On or Repair… (see `AppLocation`), and
/// Repair… is not offered while a developer service shares the label.
public func serviceMenuModel(status: BackgroundServiceStatus, developerInstallPresent: Bool, mustMoveToApplications: Bool = false) -> ServiceMenuModel {
    var model: ServiceMenuModel
    switch status {
    case .enabled:
        model = ServiceMenuModel(title: "Background service: On", actions: developerInstallPresent || mustMoveToApplications ? [.turnOff] : [.repair, .turnOff])
        if developerInstallPresent {
            model.notes.append("A developer service definition with the same label is also installed. Remove it with `cozysoc service uninstall`.")
        }
    case .notRegistered:
        model = ServiceMenuModel(title: "Background service: Off", actions: [.turnOn])
        if developerInstallPresent {
            model.notes.append("A developer service is installed. Turning on replaces it after asking.")
        }
    case .requiresApproval:
        model = ServiceMenuModel(
            title: "Background service: Needs approval",
            notes: ["Allow Cozy SOC in System Settings > General > Login Items."],
            actions: [.openLoginItemsSettings, .turnOff]
        )
    case .notFound:
        // macOS also reports this for an agent that was never registered.
        model = ServiceMenuModel(title: "Background service: Off", actions: [.turnOn])
        if developerInstallPresent {
            model.notes.append("A developer service is installed. Turning on replaces it after asking.")
        }
    case .unknown:
        model = ServiceMenuModel(
            title: "Background service: Unknown status",
            notes: ["Check Cozy SOC in System Settings > General > Login Items."],
            actions: [.openLoginItemsSettings]
        )
    }
    if mustMoveToApplications, model.actions.contains(.turnOn) {
        model.actions.removeAll { $0 == .turnOn }
        model.notes.append(AppLocation.moveToApplicationsAdvice)
    }
    return model
}

public extension ServiceMenuAction {
    var menuTitle: String {
        switch self {
        case .turnOn: "Turn On"
        case .turnOff: "Turn Off"
        case .repair: "Repair…"
        case .openLoginItemsSettings: "Open Login Items Settings"
        }
    }
}
