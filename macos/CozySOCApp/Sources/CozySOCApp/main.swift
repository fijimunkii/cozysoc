import AppKit

// Cozy SOC.app's main executable: a menu-bar app with no Dock icon
// (LSUIElement in Info.plist, and the accessory policy when run unbundled).
// A write to a web child that has just exited must fail with EPIPE, not
// terminate the app.
signal(SIGPIPE, SIG_IGN)
let application = NSApplication.shared
let delegate = AppDelegate()
application.delegate = delegate
application.setActivationPolicy(.accessory)
application.run()
