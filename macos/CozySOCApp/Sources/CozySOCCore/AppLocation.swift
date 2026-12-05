import Foundation

/// Where the app is running from. A service registered by `SMAppService` names
/// the app's current path, so the app must be in a lasting, writable place,
/// such as the Applications folder, before it registers.
public enum AppLocation {
    public static let moveToApplicationsAdvice = "Move Cozy SOC to the Applications folder and open it again to turn on the service."

    public static let moveExplanation = "Cozy SOC is running from a temporary copy macOS made of a downloaded app (App Translocation), or from a disk image or another volume. A service registered from there would stop working when that copy or volume goes away. Quit Cozy SOC, move it to the Applications folder, and open it again."

    /// True when macOS runs the app from a randomized read-only copy (App
    /// Translocation), as it does for a quarantined app opened from where it
    /// was downloaded or unpacked.
    public static func isTranslocated(bundlePath: String) -> Bool {
        URL(fileURLWithPath: bundlePath).pathComponents.contains("AppTranslocation")
    }

    /// True when the app is on a mounted volume, such as the release disk
    /// image, which is not translocated but goes away when ejected.
    public static func isOnMountedVolume(bundlePath: String) -> Bool {
        let components = URL(fileURLWithPath: bundlePath).standardizedFileURL.pathComponents
        return components.count > 2 && components[0] == "/" && components[1] == "Volumes"
    }

    /// Whether the app must be moved before it may register the service or
    /// print an erase command naming its own path. `volumeIsReadOnly` comes
    /// from the volume holding the bundle.
    public static func mustMoveToApplications(bundlePath: String, volumeIsReadOnly: Bool) -> Bool {
        isTranslocated(bundlePath: bundlePath) || isOnMountedVolume(bundlePath: bundlePath) || volumeIsReadOnly
    }
}
