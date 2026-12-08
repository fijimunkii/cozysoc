import CozySOCCore
import Foundation
import XCTest

final class ServiceRepairTests: XCTestCase {
    private static let bundledOutput = "cozysoc 0.1.1 (build 2)\nBuild channel: release.\n"

    /// A service that is on, a stamped app whose bundled controller matches
    /// it, and a running controller scripted per test.
    private struct RepairHarness {
        var base: Harness
        let running: FakeRunningController
        let kickstarter: FakeKickstarter

        init(status: BackgroundServiceStatus = .enabled, answers: [Result<String, Error>]) {
            base = Harness(status: status, loaded: status == .enabled, install: nil)
            base.versionOutput = ServiceRepairTests.bundledOutput
            base.appVersion = AppVersion(shortVersion: "0.1.1", build: "2")
            running = FakeRunningController(log: base.log, answers: answers)
            kickstarter = FakeKickstarter(log: base.log)
        }

        var repair: ServiceRepair {
            ServiceRepair(coordinator: base.coordinator, running: running, kickstarter: kickstarter, probeTimeout: 2, confirmTimeout: 3, pollInterval: 1)
        }

        /// The controller answers as the bundled build once launchd restarts it.
        func answersAfterKickstart() {
            running.answersAfterRestart = [.success("0.1.1")]
            let running = running
            kickstarter.onKickstart = { running.markRestarted() }
        }

        /// The controller answers as the bundled build once it is registered again.
        func answersAfterRegister() {
            running.answersAfterRestart = [.success("0.1.1")]
            let running = running
            let launchd = base.launchd
            base.agent.onRegister = {
                launchd.loaded = true
                running.markRestarted()
            }
        }
    }

    func testAnsweringControllerIsLeftAlone() async {
        let h = RepairHarness(answers: [.success("0.1.1")])
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .healthy(version: "0.1.1"))
        XCTAssertEqual(h.base.log.all, [])
        XCTAssertTrue(outcome.dialog.message.contains("not network coverage"))
    }

    func testAnOlderControllerIsRestartedByLaunchd() async {
        let h = RepairHarness(answers: [.success("0.1.0")])
        h.answersAfterKickstart()
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .restarted(version: "0.1.1"))
        XCTAssertEqual(h.base.log.all, ["kickstart"])
    }

    func testSilentControllerIsRegisteredAgainWhenARestartDoesNotHelp() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.answersAfterRegister()
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .reregistered(version: "0.1.1"))
        XCTAssertEqual(h.base.log.all, ["kickstart", "unregister", "register"])
        XCTAssertEqual(h.base.agent.currentStatus, .enabled)
    }

    func testAFailedKickstartStillRegistersAgain() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.kickstarter.error = SimpleError("launchctl kickstart exited 113")
        h.answersAfterRegister()
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .reregistered(version: "0.1.1"))
        XCTAssertEqual(h.base.log.all, ["kickstart", "unregister", "register"])
    }

    func testRegisteringAgainCanNeedApproval() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.agent.statusAfterRegister = .requiresApproval
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .reregisteredNeedsApproval)
        XCTAssertTrue(outcome.dialog.message.contains("Login Items"))
    }

    func testFailedRegistrationLeavesNothingRegisteredAndSaysTurnOn() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.agent.registerError = registrationRefusal
        let outcome = await h.repair.run()
        guard case .failed(.register, _, let remaining) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(remaining.contains("no Cozy SOC service is registered"))
        XCTAssertTrue(remaining.contains("Turn On"))
        XCTAssertTrue(remaining.contains("data is kept"))
        // A refusal without a replaced developer service is not retried.
        XCTAssertEqual(h.base.log.all, ["kickstart", "unregister", "register"])
    }

    func testControllerThatNeverAnswersPointsToAFreshCopy() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.agent.onRegister = { [launchd = h.base.launchd] in launchd.loaded = true }
        let outcome = await h.repair.run()
        guard case .failed(.confirm, let detail, let remaining) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(detail.contains("0.1.1"))
        XCTAssertEqual(remaining, ServiceRepair.reinstallAdvice)
        XCTAssertEqual(h.base.agent.currentStatus, .enabled)
    }

    func testFailedUnregisterKeepsTheServiceRegistered() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.agent.unregisterError = SimpleError("Operation not permitted")
        let outcome = await h.repair.run()
        guard case .failed(.unregister, _, let remaining) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(remaining.contains("still registered"))
        XCTAssertFalse(h.base.log.all.contains("register"))
    }

    func testAJobThatDoesNotStopIsNotRegisteredOver() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.launchd.stuck = true
        let outcome = await h.repair.run()
        guard case .failed(.unregister, _, _) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertEqual(h.base.log.all, ["kickstart", "unregister"])
    }

    func testNothingIsCheckedOrChangedWhenTheServiceIsNotOn() async {
        for status in [BackgroundServiceStatus.notRegistered, .notFound, .requiresApproval, .unknown] {
            let h = RepairHarness(status: status, answers: [.success("0.1.1")])
            let outcome = await h.repair.run()
            XCTAssertEqual(outcome, .notOn(status))
            XCTAssertEqual(h.base.log.all, [], "\(status)")
            XCTAssertEqual(h.running.statusCalls, 0, "\(status)")
        }
    }

    func testATemporaryCopyChangesNothing() async {
        var h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.mustMoveToApplications = true
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .refusedLocation)
        XCTAssertEqual(h.base.log.all, [])
    }

    func testADeveloperServiceIsNeverRemovedByRepair() async {
        var h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.plist.install = Harness.developerInstall
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .refusedDeveloperInstall(path: Harness.developerInstall.path))
        XCTAssertEqual(h.base.log.all, [])
        XCTAssertNotNil(h.base.plist.install)
    }

    func testAMismatchedBundledControllerIsReportedAsADamagedApp() async {
        var h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.versionOutput = "cozysoc 0.1.0 (build 1)\n"
        let outcome = await h.repair.run()
        guard case .damagedApp = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertEqual(h.base.log.all, [])
        XCTAssertTrue(outcome.dialog.message.contains("Download Cozy SOC again"))
    }

    func testAnUnreadableBundledControllerIsReportedAsADamagedApp() async {
        var h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.versionError = SimpleError("No such file or directory")
        guard case .damagedApp = await h.repair.run() else {
            return XCTFail("expected damagedApp")
        }
        XCTAssertEqual(h.base.log.all, [])
    }
}
