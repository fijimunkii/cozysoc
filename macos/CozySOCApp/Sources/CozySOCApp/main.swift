import AppKit

// Cozy SOC.app's main executable: a menu-bar app with no Dock icon
// (LSUIElement in Info.plist, and the accessory policy when run unbundled).
let application = NSApplication.shared
let delegate = AppDelegate()
application.delegate = delegate
application.setActivationPolicy(.accessory)
application.run()
