import CozySOCCore
import XCTest

final class ServiceMenuTests: XCTestCase {
    func testEachStatusMapsToItsActions() {
        let cases: [(BackgroundServiceStatus, String, [ServiceMenuAction])] = [
            (.enabled, "Background service: On", [.repair, .turnOff]),
            (.notRegistered, "Background service: Off", [.turnOn]),
            (.requiresApproval, "Background service: Needs approval", [.openLoginItemsSettings, .turnOff]),
            (.notFound, "Background service: Off", [.turnOn]),
            (.unknown, "Background service: Unknown status", [.openLoginItemsSettings]),
        ]
        for (status, title, actions) in cases {
            let model = serviceMenuModel(status: status, developerInstallPresent: false)
            XCTAssertEqual(model.title, title, "\(status)")
            XCTAssertEqual(model.actions, actions, "\(status)")
        }
    }

    func testRequiresApprovalExplainsWhere() {
        let model = serviceMenuModel(status: .requiresApproval, developerInstallPresent: false)
        XCTAssertTrue(model.notes.contains { $0.contains("Login Items") })
    }

    func testDeveloperInstallIsMentionedWithoutChangingActions() {
        let off = serviceMenuModel(status: .notRegistered, developerInstallPresent: true)
        XCTAssertEqual(off.actions, [.turnOn])
        XCTAssertTrue(off.notes.contains { $0.contains("replaces it after asking") })

        let on = serviceMenuModel(status: .enabled, developerInstallPresent: true)
        XCTAssertEqual(on.actions, [.turnOff])
        XCTAssertTrue(on.notes.contains { $0.contains("cozysoc service uninstall") })

        XCTAssertTrue(serviceMenuModel(status: .notRegistered, developerInstallPresent: false).notes.isEmpty)
    }

    func testRepairIsNotOfferedWhereTheRunningControllerMayNotBeThisApps() {
        XCTAssertEqual(serviceMenuModel(status: .enabled, developerInstallPresent: false, mustMoveToApplications: true).actions, [.turnOff])
        XCTAssertEqual(serviceMenuModel(status: .enabled, developerInstallPresent: true).actions, [.turnOff])
        for status in [BackgroundServiceStatus.notRegistered, .notFound, .requiresApproval, .unknown] {
            XCTAssertFalse(serviceMenuModel(status: status, developerInstallPresent: false).actions.contains(.repair), "\(status)")
        }
    }

    func testActionTitles() {
        XCTAssertEqual(ServiceMenuAction.turnOn.menuTitle, "Turn On")
        XCTAssertEqual(ServiceMenuAction.turnOff.menuTitle, "Turn Off")
        XCTAssertEqual(ServiceMenuAction.repair.menuTitle, "Repair…")
        XCTAssertEqual(ServiceMenuAction.openLoginItemsSettings.menuTitle, "Open Login Items Settings")
    }
}
