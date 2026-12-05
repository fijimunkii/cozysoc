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
/// that is on is not evidence of network coverage. A translocated app offers
/// no Turn On (see `AppLocation`).
public func serviceMenuModel(status: BackgroundServiceStatus, developerInstallPresent: Bool, translocated: Bool = false) -> ServiceMenuModel {
    var model: ServiceMenuModel
    switch status {
    case .enabled:
        model = ServiceMenuModel(title: "Background service: On", actions: [.turnOff])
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
    if translocated, model.actions.contains(.turnOn) {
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
        case .openLoginItemsSettings: "Open Login Items Settings"
        }
    }
}

/// Where the app is running from.
public enum AppLocation {
    public static let moveToApplicationsAdvice = "Move Cozy SOC to the Applications folder and open it again to turn on the service."

    /// True when macOS runs the app from a randomized read-only copy (App
    /// Translocation), as it does for a quarantined app opened from where it
    /// was downloaded or unpacked. A service registered from there would name
    /// a path that disappears, and an erase command would name it too.
    public static func isTranslocated(bundlePath: String) -> Bool {
        URL(fileURLWithPath: bundlePath).pathComponents.contains("AppTranslocation")
    }

    public static let translocatedExplanation = "Cozy SOC is running from a temporary copy that macOS made because the app has not been moved since it was downloaded (App Translocation). Quit Cozy SOC, move it to the Applications folder, and open it again."
}

/// What the app is doing to the background service. While one runs, Quit is
/// refused, so a step such as a migration is never cut off halfway without the
/// person being told what state is left.
public enum ServiceOperation: Sendable, Equatable {
    case turningOn
    case turningOff
    case uninstalling

    public var menuLabel: String {
        switch self {
        case .turningOn: "Turning on…"
        case .turningOff: "Turning off…"
        case .uninstalling: "Uninstalling…"
        }
    }
}

public enum TerminationDecision: Sendable, Equatable {
    case allow
    case refuse(title: String, message: String)
}

public func terminationDecision(during operation: ServiceOperation?) -> TerminationDecision {
    guard let operation else {
        return .allow
    }
    let what: String
    switch operation {
    case .turningOn: what = "turning on the background service"
    case .turningOff: what = "turning off the background service"
    case .uninstalling: what = "uninstalling the background service"
    }
    return .refuse(
        title: "Cozy SOC is still working",
        message: "Cozy SOC is \(what). Quitting now could leave the service half changed without telling you what remains. Quit again once it reports the result; this takes at most about a minute."
    )
}
