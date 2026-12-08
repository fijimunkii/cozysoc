import CozySOCCore
import Foundation
import XCTest

/// The controller answering on the state directory, scripted per test. After
/// `switchAnswers()` it gives `answersAfterSwitch` instead.
final class FakeAnsweringController: AnsweringController, @unchecked Sendable {
    private let lock = NSLock()
    var answers: [Result<RunningProcess, Error>]
    var answersAfterSwitch: [Result<RunningProcess, Error>] = []
    private var switched = false
    private(set) var calls = 0

    init(answers: [Result<RunningProcess, Error>]) {
        self.answers = answers
    }

    func answeringProcess() async throws -> RunningProcess {
        try lock.withLock { () -> Result<RunningProcess, Error> in
            calls += 1
            if switched && !answersAfterSwitch.isEmpty {
                return answersAfterSwitch.count > 1 ? answersAfterSwitch.removeFirst() : answersAfterSwitch[0]
            }
            return answers.count > 1 ? answers.removeFirst() : answers[0]
        }.get()
    }

    func switchAnswers() {
        lock.withLock { switched = true }
    }
}

final class FakeProcessInspector: ProcessInspector, @unchecked Sendable {
    var processes: [Int32: ProcessDescription] = [:]

    func describe(pid: Int32) -> ProcessDescription? {
        processes[pid]
    }
}

final class ServiceRepairTests: XCTestCase {
    private static let bundledOutput = "cozysoc 0.1.1 (build 2)\nBuild channel: release.\n"
    private static let executable = "/Applications/Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc"
    /// launchd's controller from this app before and after a restart, and one
    /// started some other way.
    private static let oldService = RunningProcess(version: "0.1.0", pid: 500)
    private static let service = RunningProcess(version: "0.1.1", pid: 600)
    private static let manual = RunningProcess(version: "0.1.1", pid: 700)

    private struct RepairHarness {
        var base: Harness
        let controller: FakeAnsweringController
        let processes = FakeProcessInspector()
        let kickstarter: FakeKickstarter

        init(status: BackgroundServiceStatus = .enabled, answers: [Result<RunningProcess, Error>]) {
            base = Harness(status: status, loaded: status == .enabled, install: nil)
            base.versionOutput = ServiceRepairTests.bundledOutput
            base.appVersion = AppVersion(shortVersion: "0.1.1", build: "2")
            controller = FakeAnsweringController(answers: answers)
            kickstarter = FakeKickstarter(log: base.log)
            let underLaunchd = ProcessDescription(executablePath: ServiceRepairTests.executable, parentPID: 1)
            processes.processes = [
                ServiceRepairTests.oldService.pid: underLaunchd,
                ServiceRepairTests.service.pid: underLaunchd,
                ServiceRepairTests.manual.pid: ProcessDescription(executablePath: ServiceRepairTests.executable, parentPID: 321),
            ]
        }

        var repair: ServiceRepair {
            ServiceRepair(coordinator: base.coordinator, controller: controller, processes: processes, kickstarter: kickstarter, expectedExecutable: ServiceRepairTests.executable, probeTimeout: 2, confirmTimeout: 3, pollInterval: 1)
        }

        /// The bundled build answers once launchd restarts the job.
        func answersAfterKickstart() {
            controller.answersAfterSwitch = [.success(ServiceRepairTests.service)]
            let controller = controller
            kickstarter.onKickstart = { controller.switchAnswers() }
        }

        /// The bundled build answers once the agent is registered again.
        func answersAfterRegister() {
            controller.answersAfterSwitch = [.success(ServiceRepairTests.service)]
            let controller = controller
            let launchd = base.launchd
            base.agent.onRegister = {
                launchd.loaded = true
                controller.switchAnswers()
            }
        }
    }

    func testTheServicesOwnControllerIsLeftAlone() async {
        let h = RepairHarness(answers: [.success(Self.service)])
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .healthy(version: "0.1.1"))
        XCTAssertEqual(h.base.log.all, [])
        XCTAssertTrue(outcome.dialog.message.contains("not network coverage"))
    }

    func testAnOlderControllerIsRestartedByLaunchd() async {
        let h = RepairHarness(answers: [.success(Self.oldService)])
        h.answersAfterKickstart()
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .restarted(version: "0.1.1"))
        XCTAssertEqual(h.base.log.all, ["kickstart"])
    }

    func testAControllerStartedOutsideTheServiceIsNamedAndNothingChanges() async {
        let h = RepairHarness(answers: [.success(Self.manual)])
        let outcome = await h.repair.run()
        guard case .otherController(let detail) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(detail.contains("700"))
        XCTAssertEqual(h.base.log.all, [])
    }

    func testAnotherExecutableAnsweringIsNamedAndNothingChanges() async {
        let h = RepairHarness(answers: [.success(RunningProcess(version: "0.1.1", pid: 800))])
        h.processes.processes[800] = ProcessDescription(executablePath: "/Users/person/cozysoc/cozysoc", parentPID: 1)
        let outcome = await h.repair.run()
        guard case .otherController(let detail) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(detail.contains("/Users/person/cozysoc/cozysoc"))
        XCTAssertEqual(h.base.log.all, [])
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

    func testAProcessThatCannotBeInspectedIsNotTakenAsTheService() async {
        let h = RepairHarness(answers: [.success(RunningProcess(version: "0.1.1", pid: 900))])
        h.answersAfterRegister()
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .reregistered(version: "0.1.1"))
    }

    func testWaitsAreBoundedInElapsedTimeNotAttempts() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.agent.onRegister = { [launchd = h.base.launchd] in launchd.loaded = true }
        _ = await h.repair.run()
        // Probe 2 s, after the kickstart 3 s, after registering 3 s, plus the
        // 1 s stop timeout: each wait stops once its time has passed.
        let total = h.base.sleeper.all.reduce(0, +)
        XCTAssertLessThanOrEqual(total, 2 + 3 + 3 + 1 + 0.001)
    }

    func testRegisteringAgainCanNeedApproval() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.agent.statusAfterRegister = .requiresApproval
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .needsApproval)
        XCTAssertTrue(outcome.offersLoginItemsSettings)
    }

    func testApprovalWithdrawnWhileConfirmingIsReportedAsApproval() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        let agent = h.base.agent
        h.base.agent.onRegister = { [launchd = h.base.launchd] in launchd.loaded = true }
        h.base.sleeper.afterWait = { if agent.currentStatus == .enabled && h.base.log.all.contains("register") { agent.currentStatus = .requiresApproval } }
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .needsApproval)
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
        // A refusal is not retried: no developer service was replaced.
        XCTAssertEqual(h.base.log.all, ["kickstart", "unregister", "register"])
    }

    func testARegistrationWonByAnotherCopyIsNotReportedAsRepaired() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.agent.registerError = SimpleError("already registered")
        h.base.agent.statusAfterFailedRegister = .enabled
        let outcome = await h.repair.run()
        guard case .failed(.register, _, let remaining) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(remaining.contains("another copy"))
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
        guard case .failed(.unregister, _, let remaining) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(remaining.contains("registration was removed"))
        XCTAssertEqual(h.base.log.all, ["kickstart", "unregister"])
    }

    func testATurnOffElsewhereStopsTheRepairBeforeItUnregisters() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        let agent = h.base.agent
        h.kickstarter.onKickstart = { agent.currentStatus = .notRegistered }
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .changedMeanwhile(.notRegistered))
        XCTAssertEqual(h.base.log.all, ["kickstart"])
    }

    func testADeveloperServiceInstalledMeanwhileIsNeitherKickstartedNorUnregistered() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        let plist = h.base.plist
        h.base.sleeper.afterWait = { plist.install = Harness.developerInstall }
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .refusedDeveloperInstall(path: Harness.developerInstall.path, changed: false))
        XCTAssertEqual(h.base.log.all, [])
    }

    func testNothingIsCheckedOrChangedWhenTheServiceIsNotOn() async {
        for status in [BackgroundServiceStatus.notRegistered, .notFound, .requiresApproval, .unknown] {
            let h = RepairHarness(status: status, answers: [.success(Self.service)])
            let outcome = await h.repair.run()
            XCTAssertEqual(outcome, .notOn(status))
            XCTAssertEqual(h.base.log.all, [], "\(status)")
            XCTAssertEqual(h.controller.calls, 0, "\(status)")
        }
        XCTAssertTrue(RepairOutcome.notOn(.unknown).dialog.message.contains("Login Items"))
        XCTAssertTrue(RepairOutcome.notOn(.notRegistered).dialog.message.contains("Turn On"))
    }

    func testATemporaryCopyChangesNothing() async {
        var h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.mustMoveToApplications = true
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .refusedLocation)
        XCTAssertEqual(h.base.log.all, [])
    }

    func testADeveloperServiceIsNeverRemovedByRepair() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.plist.install = Harness.developerInstall
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .refusedDeveloperInstall(path: Harness.developerInstall.path, changed: false))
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

    func testStatusOutputYieldsVersionAndProcessID() {
        let good = Data(#"{"controller_version":"0.1.1","pid":600,"build_channel":"release"}"#.utf8)
        XCTAssertEqual(runningControllerProcess(fromStatusOutput: good), RunningProcess(version: "0.1.1", pid: 600))
        for bad in [#"{"controller_version":"0.1.1"}"#, #"{"controller_version":"0.1.1","pid":"600"}"#, #"{"controller_version":"0.1.1","pid":1}"#, #"{"controller_version":"0.1.1","pid":6.5}"#, #"{"controller_version":"0.1.1","pid":99999999999}"#, #"{"controller_version":"0.1.1","pid":true}"#] {
            XCTAssertNil(runningControllerProcess(fromStatusOutput: Data(bad.utf8)), bad)
        }
    }
}
