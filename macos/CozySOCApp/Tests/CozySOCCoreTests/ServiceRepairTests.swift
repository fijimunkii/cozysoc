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
    /// Processes that exit right after they are first inspected.
    var exitAfterFirstLook: Set<Int32> = []

    func describe(pid: Int32) -> ProcessDescription? {
        let description = processes[pid]
        if exitAfterFirstLook.contains(pid) {
            processes[pid] = nil
        }
        return description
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
            base.launchd.pid = status == .enabled ? ServiceRepairTests.oldService.pid : nil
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
            let launchd = base.launchd
            kickstarter.onKickstart = {
                launchd.pid = ServiceRepairTests.service.pid
                controller.switchAnswers()
            }
        }

        /// The bundled build answers once the agent is registered again.
        func answersAfterRegister() {
            controller.answersAfterSwitch = [.success(ServiceRepairTests.service)]
            let controller = controller
            let launchd = base.launchd
            base.agent.onRegister = {
                launchd.loaded = true
                launchd.pid = ServiceRepairTests.service.pid
                controller.switchAnswers()
            }
        }
    }

    func testTheServicesOwnControllerIsLeftAlone() async {
        let h = RepairHarness(answers: [.success(Self.service)])
        h.base.launchd.pid = Self.service.pid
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
        guard case .otherController(let detail, false) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(detail.contains("700"))
        XCTAssertEqual(h.base.log.all, [])
    }

    func testAControllerReparentedToLaunchdIsNotTakenForTheService() async {
        // Started from Terminal, whose shell then exited: its parent is now
        // launchd, but launchd's job is a different process.
        let h = RepairHarness(answers: [.success(Self.manual)])
        h.processes.processes[Self.manual.pid] = ProcessDescription(executablePath: Self.executable, parentPID: 1)
        let outcome = await h.repair.run()
        guard case .otherController(let detail, false) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(detail.contains("700"))
        XCTAssertEqual(h.base.log.all, [])
    }

    func testAnAnswerWhileLaunchdsReportIsUnreadableIsNeitherHealthyNorBlamed() async {
        let h = RepairHarness(answers: [.success(Self.service)])
        h.base.launchd.stateUnreadable = true
        let launchd = h.base.launchd
        h.answersAfterKickstart()
        let kickstart = h.kickstarter.onKickstart
        h.kickstarter.onKickstart = {
            launchd.stateUnreadable = false
            kickstart?()
        }
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .restarted(version: "0.1.1"))
        XCTAssertEqual(h.base.log.all, ["kickstart"])
    }

    func testAManualControllerTakingOverAfterRegisteringSaysTheServiceIsRegistered() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.controller.answersAfterSwitch = [.success(Self.manual)]
        let controller = h.controller
        h.base.agent.onRegister = { [launchd = h.base.launchd] in
            launchd.loaded = true
            launchd.pid = Self.service.pid
            controller.switchAnswers()
        }
        let outcome = await h.repair.run()
        guard case .otherController(_, true) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(outcome.dialog.message.contains("registered again"))
    }

    func testAControllerThatExitsAsLaunchdReplacesItIsNotTakenForAManualOne() async {
        // The old controller answers, then launchd replaces it before its
        // job's process ID is read.
        let h = RepairHarness(answers: [.success(Self.oldService)])
        h.base.launchd.pid = Self.service.pid
        h.processes.exitAfterFirstLook = [Self.oldService.pid]
        h.answersAfterKickstart()
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .restarted(version: "0.1.1"))
    }

    func testATerminalControllerThatKeepsTheJobFromStartingIsNamedNotReinstalled() async {
        // launchd's job exits at startup, so it never has a process ID, while
        // a controller started from Terminal answers throughout.
        let h = RepairHarness(answers: [.success(Self.manual)])
        h.base.launchd.pid = nil
        let outcome = await h.repair.run()
        guard case .otherController(let detail, false) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(detail.contains("700"))
        XCTAssertEqual(h.base.log.all, [])
    }

    func testAReparentedControllerThatKeepsAnsweringWhileTheJobIsDownIsNamed() async {
        let h = RepairHarness(answers: [.success(Self.manual)])
        h.base.launchd.pid = nil
        h.processes.processes[Self.manual.pid] = ProcessDescription(executablePath: Self.executable, parentPID: 1)
        let outcome = await h.repair.run()
        guard case .otherController(let detail, false) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(detail.contains("700"))
        // It was given the whole probe time before being named.
        XCTAssertEqual(h.base.log.all, [])
        XCTAssertGreaterThan(h.controller.calls, 1)
    }

    func testTheServicesOwnControllerExitingAsLaunchdRestartsItIsNotNamed() async {
        // It answers, then exits before launchd's report is read, and the
        // job is between restarts for the rest of the wait.
        let h = RepairHarness(answers: [.success(Self.oldService)])
        h.base.launchd.pid = nil
        h.processes.exitAfterFirstLook = [Self.oldService.pid]
        h.answersAfterKickstart()
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .restarted(version: "0.1.1"))
    }

    func testAServiceRunFromAnotherCopyOfTheAppIsRegisteredAgainFromThisOne() async {
        let h = RepairHarness(answers: [.success(RunningProcess(version: "0.1.1", pid: 500))])
        h.processes.processes[500] = ProcessDescription(executablePath: "/Users/person/Downloads/Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc", parentPID: 1)
        h.answersAfterRegister()
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .reregistered(version: "0.1.1"))
        XCTAssertEqual(h.base.log.all, ["kickstart", "unregister", "register"])
    }

    func testTheStopWaitDoesNotOutlastItsTimeWhenTheMacSleeps() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.launchd.stuck = true
        let coordinator = h.base.coordinator
        try? await h.base.agent.unregister()
        h.base.sleeper.asleepOnFirstWait = 3600
        let outcome = await coordinator.turnOff()
        guard case .failed = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        // One query, one wait that overslept, one query on waking, which
        // reports what launchd says now, and no further wait.
        XCTAssertEqual(h.base.launchd.queries, 2)
        XCTAssertEqual(h.base.sleeper.all.count, 1)
    }

    func testAnUncheckableDeveloperPathAfterStoppingSaysTheServiceIsOff() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        let plist = h.base.plist
        h.base.launchd.onUnloadQuery = { plist.inspectError = SimpleError("is a directory") }
        let outcome = await h.repair.run()
        guard case .refusedDeveloperPlist(let reason) = outcome else {
            return XCTFail("unexpected \(outcome)")
        }
        XCTAssertTrue(reason.contains("no Cozy SOC service is registered"))
        XCTAssertFalse(h.base.log.all.contains("register"))
    }

    func testAnotherExecutableAnsweringIsNamedAndNothingChanges() async {
        let h = RepairHarness(answers: [.success(RunningProcess(version: "0.1.1", pid: 800))])
        h.processes.processes[800] = ProcessDescription(executablePath: "/Users/person/cozysoc/cozysoc", parentPID: 1)
        let outcome = await h.repair.run()
        guard case .otherController(let detail, false) = outcome else {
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

    func testNoStatusCallStartsAfterTheTimeIsUp() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.agent.onRegister = { [launchd = h.base.launchd] in launchd.loaded = true }
        // The Mac sleeps through the first wait, past every deadline.
        h.base.sleeper.asleepOnFirstWait = 3600
        _ = await h.repair.run()
        // The probe makes one call and none after the oversleep. Each
        // confirmation then calls at 0, 1 and 2 seconds of its 3.
        XCTAssertEqual(h.controller.calls, 1 + 3 + 3)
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

    func testARefusedRegistrationThatNeedsApprovalOffersLoginItems() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        h.base.agent.registerError = registrationRefusal
        h.base.agent.statusAfterFailedRegister = .requiresApproval
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .needsApproval)
    }

    func testApprovalWithdrawnAsTheControllerAnswersIsNotReportedAsRepaired() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        let agent = h.base.agent
        h.answersAfterRegister()
        // The reply is valid, but approval is withdrawn by the time it lands:
        // the status read right after registering still says enabled.
        let original = h.base.agent.onRegister
        h.base.agent.onRegister = {
            original?()
            agent.withdrawApprovalAfterReads = 1
        }
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .needsApproval)
    }

    func testATurnOffElsewhereDuringUnregisterIsNotReportedAsStillRegistered() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        let agent = h.base.agent
        h.base.agent.unregisterError = SimpleError("Operation not permitted")
        h.base.agent.beforeUnregister = { agent.currentStatus = .notRegistered }
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .changedMeanwhile(.notRegistered))
    }

    func testADeveloperServiceWrittenWhileStoppingIsNotRegisteredOver() async {
        let h = RepairHarness(answers: [.failure(notAnswering)])
        let plist = h.base.plist
        h.base.launchd.onUnloadQuery = {
            if plist.install == nil { plist.install = Harness.developerInstall }
        }
        let outcome = await h.repair.run()
        XCTAssertEqual(outcome, .refusedDeveloperInstall(path: Harness.developerInstall.path, changed: true))
        XCTAssertFalse(h.base.log.all.contains("register"))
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
        XCTAssertFalse(remaining.contains("Turn Off"))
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

    func testLaunchctlPrintYieldsOnlyTheJobsOwnStateAndProcessID() {
        func state(_ text: String) -> LaunchdJobState { launchdJobState(fromPrintOutput: Data(text.utf8)) }
        XCTAssertEqual(state("gui/501/com.cozysoc.controller = {\n\tactive count = 1\n\tstate = running\n\tpid = 73838\n\tendpoints = {\n\t\tpid = 12\n\t}\n}\n"), .running(pid: 73838))
        XCTAssertEqual(state("gui/501/x = {\n\tstate = not running\n\tendpoints = {\n\t\tpid = 12\n\t}\n}\n"), .notRunning)
        XCTAssertEqual(state("gui/501/x = {\n\tstate = spawn scheduled\n}\n"), .notRunning)
        XCTAssertEqual(state("gui/501/x = {\n\tstate = running\n}\n"), .unknown)
        XCTAssertEqual(state("gui/501/x = {\n\t\tstate = not running\n}\n"), .unknown)
        XCTAssertEqual(state("\tstate = running\n\tpid = 12a\n"), .unknown)
        XCTAssertEqual(state("\tstate = running\n\tpid = 1\n"), .unknown)
        XCTAssertEqual(state("\tstate = running\n\tpid = 99999999999\n"), .unknown)
        XCTAssertEqual(state("\tstate = not running\n\tpid = 600\n"), .unknown)
        XCTAssertEqual(state(""), .unknown)
    }

    func testStatusOutputYieldsVersionAndProcessID() {
        let good = Data(#"{"controller_version":"0.1.1","pid":600,"build_channel":"release"}"#.utf8)
        XCTAssertEqual(runningControllerProcess(fromStatusOutput: good), RunningProcess(version: "0.1.1", pid: 600))
        for bad in [#"{"controller_version":"0.1.1"}"#, #"{"controller_version":"0.1.1","pid":"600"}"#, #"{"controller_version":"0.1.1","pid":1}"#, #"{"controller_version":"0.1.1","pid":6.5}"#, #"{"controller_version":"0.1.1","pid":99999999999}"#, #"{"controller_version":"0.1.1","pid":true}"#] {
            XCTAssertNil(runningControllerProcess(fromStatusOutput: Data(bad.utf8)), bad)
        }
    }
}
