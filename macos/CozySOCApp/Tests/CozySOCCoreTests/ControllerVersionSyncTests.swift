import CozySOCCore
import Foundation
import XCTest

/// The controller launchd runs, as `cozysoc status` and `cozysoc controller
/// restart` see it. Each answer is taken from a script of results.
final class FakeRunningController: RunningController, @unchecked Sendable {
    let log: CallLog
    private let lock = NSLock()
    /// Answers to runningVersion, in order; the last repeats.
    var answers: [Result<String, Error>]
    var restartError: Error?
    /// Answers after a restart or kickstart, in order; the last repeats.
    var answersAfterRestart: [Result<String, Error>] = []
    private var restarted = false
    private(set) var statusCalls = 0

    init(log: CallLog, answers: [Result<String, Error>]) {
        self.log = log
        self.answers = answers
    }

    func runningVersion() async throws -> String {
        try nextAnswer().get()
    }

    private func nextAnswer() -> Result<String, Error> {
        lock.withLock {
            statusCalls += 1
            if restarted && !answersAfterRestart.isEmpty {
                return answersAfterRestart.count > 1 ? answersAfterRestart.removeFirst() : answersAfterRestart[0]
            }
            return answers.count > 1 ? answers.removeFirst() : answers[0]
        }
    }

    func requestRestart() async throws {
        log.add("restart-request")
        if let restartError {
            throw restartError
        }
        markRestarted()
    }

    func markRestarted() {
        lock.lock()
        restarted = true
        lock.unlock()
    }
}

final class FakeKickstarter: ControllerKickstarter, @unchecked Sendable {
    let log: CallLog
    var error: Error?
    var onKickstart: (() -> Void)?

    init(log: CallLog) {
        self.log = log
    }

    func kickstart() async throws {
        log.add("kickstart")
        if let error {
            throw error
        }
        onKickstart?()
    }
}

let notAnswering = SimpleError("connect: no such file or directory")

struct SyncHarness {
    let log = CallLog()
    let agent: FakeAgent
    let plist: FakePlistStore
    let running: FakeRunningController
    let kickstarter: FakeKickstarter
    var bundledOutput = "cozysoc 0.2.0 (build 14)\nBuild channel: developer.\n"
    var bundledError: Error?
    var mustMoveToApplications = false

    init(status: BackgroundServiceStatus = .enabled, install: DeveloperInstall? = nil, answers: [Result<String, Error>]) {
        agent = FakeAgent(log: log, status: status)
        plist = FakePlistStore(log: log, install: install)
        running = FakeRunningController(log: log, answers: answers)
        kickstarter = FakeKickstarter(log: log)
        let running = running
        kickstarter.onKickstart = { running.markRestarted() }
    }

    var sync: ControllerVersionSync {
        ControllerVersionSync(
            agent: agent,
            developerPlist: plist,
            bundledVersion: FakeVersionReader(output: bundledOutput, error: bundledError),
            running: running,
            kickstarter: kickstarter,
            mustMoveToApplications: mustMoveToApplications,
            sleeper: InstantSleeper(),
            answerTimeout: 3,
            confirmTimeout: 5,
            pollInterval: 1
        )
    }
}

final class ControllerVersionSyncTests: XCTestCase {
    func testMatchingVersionsChangeNothing() async {
        let h = SyncHarness(answers: [.success("0.2.0")])
        let outcome = await h.sync.run()
        XCTAssertEqual(outcome, .matched(version: "0.2.0"))
        XCTAssertEqual(h.log.all, [])
    }

    func testALeadingVIsIgnoredAndDeveloperBuildsMatch() async {
        var h = SyncHarness(answers: [.success("v0.2.0")])
        var outcome = await h.sync.run()
        XCTAssertEqual(outcome, .matched(version: "0.2.0"))

        h = SyncHarness(answers: [.success("dev")])
        h.bundledOutput = developerVersionOutput
        outcome = await h.sync.run()
        XCTAssertEqual(outcome, .matched(version: "dev"))
        XCTAssertEqual(h.log.all, [])
    }

    func testAMismatchAsksTheControllerToRestartAndWaitsForTheBundledVersion() async {
        let h = SyncHarness(answers: [.success("0.1.0")])
        // The old controller still answers once while it stops, then nothing
        // answers during launchd's throttle, then the new build answers.
        h.running.answersAfterRestart = [.success("0.1.0"), .failure(notAnswering), .success("0.2.0")]
        let outcome = await h.sync.run()
        XCTAssertEqual(outcome, .restarted(from: "0.1.0", to: "0.2.0"))
        XCTAssertEqual(h.log.all, ["restart-request"])
    }

    func testKickstartIsTheFallbackOnlyWhenTheRestartRequestIsNotAnswered() async {
        let h = SyncHarness(answers: [.success("0.1.0")])
        h.running.restartError = notAnswering
        h.running.answersAfterRestart = [.success("0.2.0")]
        let outcome = await h.sync.run()
        XCTAssertEqual(outcome, .kickstarted(from: "0.1.0", to: "0.2.0"))
        XCTAssertEqual(h.log.all, ["restart-request", "kickstart"])
    }

    func testBothRestartPathsFailing() async {
        let h = SyncHarness(answers: [.success("0.1.0")])
        h.running.restartError = notAnswering
        h.kickstarter.error = SimpleError("launchctl kickstart exited 113")
        let outcome = await h.sync.run()
        guard case .failed(let from, let to, let detail) = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual(from, "0.1.0")
        XCTAssertEqual(to, "0.2.0")
        XCTAssertTrue(detail.contains("kickstart"))
        XCTAssertEqual(h.log.all, ["restart-request", "kickstart"])
    }

    func testARestartThatNeverBringsTheBundledVersionIsUnconfirmed() async {
        // For example, launchd runs another copy of the app.
        let h = SyncHarness(answers: [.success("0.1.0")])
        h.running.answersAfterRestart = [.success("0.1.0")]
        let outcome = await h.sync.run()
        guard case .unconfirmed(let from, let to, let detail) = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual([from, to], ["0.1.0", "0.2.0"])
        XCTAssertTrue(detail.contains("still reports 0.1.0"))
        // One request, no kickstart, no loop of restarts.
        XCTAssertEqual(h.log.all, ["restart-request"])
    }

    func testAControllerThatDoesNotAnswerIsLeftAlone() async {
        // Its version is unknown, and it may be starting up or migrating its
        // database, so it is neither asked to restart nor kickstarted.
        let h = SyncHarness(answers: [.failure(notAnswering)])
        let outcome = await h.sync.run()
        guard case .notAnswering = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual(h.log.all, [])
        XCTAssertEqual(h.running.statusCalls, 4)
    }

    func testAControllerStartingUpIsWaitedFor() async {
        let h = SyncHarness(answers: [.failure(notAnswering), .failure(notAnswering), .success("0.2.0")])
        let outcome = await h.sync.run()
        XCTAssertEqual(outcome, .matched(version: "0.2.0"))
    }

    func testAnUnreadableRunningVersionIsNotActedOn() async {
        let h = SyncHarness(answers: [.success("0.1.0; rm -rf")])
        let outcome = await h.sync.run()
        guard case .notAnswering = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual(h.log.all, [])
    }

    func testSkipsWhenTheServiceIsNotOn() async {
        for status in [BackgroundServiceStatus.notRegistered, .notFound, .requiresApproval, .unknown] {
            let h = SyncHarness(status: status, answers: [.success("0.1.0")])
            let outcome = await h.sync.run()
            guard case .skipped = outcome else {
                return XCTFail("\(status): \(outcome)")
            }
            XCTAssertEqual(h.log.all, [])
            XCTAssertEqual(h.running.statusCalls, 0)
        }
    }

    func testSkipsForADeveloperInstallOrATemporaryCopy() async {
        var h = SyncHarness(install: Harness.developerInstall, answers: [.success("0.1.0")])
        var outcome = await h.sync.run()
        guard case .skipped = outcome else {
            return XCTFail("\(outcome)")
        }
        h = SyncHarness(answers: [.success("0.1.0")])
        h.plist.inspectError = SimpleError("not a regular file")
        outcome = await h.sync.run()
        guard case .skipped = outcome else {
            return XCTFail("\(outcome)")
        }
        h = SyncHarness(answers: [.success("0.1.0")])
        h.mustMoveToApplications = true
        outcome = await h.sync.run()
        guard case .skipped = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual(h.log.all, [])
    }

    func testAnUnreadableBundledVersionRestartsNothing() async {
        var h = SyncHarness(answers: [.success("0.1.0")])
        h.bundledError = SimpleError("cozysoc version exited 1")
        var outcome = await h.sync.run()
        guard case .bundledVersionUnreadable = outcome else {
            return XCTFail("\(outcome)")
        }
        h = SyncHarness(answers: [.success("0.1.0")])
        h.bundledOutput = "something else"
        outcome = await h.sync.run()
        guard case .bundledVersionUnreadable = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual(h.log.all, [])
    }

    /// ADR 0012 §4: the controller stays registered throughout an update.
    /// Whatever happens, the check never registers, unregisters or boots out.
    func testNeverChangesTheRegistration() async {
        let scenarios: [(SyncHarness) -> Void] = [
            { _ in },
            { $0.running.restartError = notAnswering },
            { $0.running.restartError = notAnswering; $0.kickstarter.error = notAnswering },
            { $0.running.answersAfterRestart = [.failure(notAnswering)] },
        ]
        for scenario in scenarios {
            let h = SyncHarness(answers: [.success("0.1.0")])
            scenario(h)
            _ = await h.sync.run()
            XCTAssertTrue(h.log.all.allSatisfy { ["restart-request", "kickstart"].contains($0) }, "\(h.log.all)")
            XCTAssertEqual(h.agent.status(), .enabled)
        }
    }

    func testLogMessagesNameTheVersions() {
        XCTAssertEqual(ControllerSyncOutcome.restarted(from: "0.1.0", to: "0.2.0").logMessage,
                       "running controller 0.1.0 restarted on request; 0.2.0 now answers")
        XCTAssertTrue(ControllerSyncOutcome.kickstarted(from: "0.1.0", to: "0.2.0").logMessage.contains("launchd restarted it"))
    }

    func testStatusOutputParsing() {
        let status = Data("""
        {
          "api_version": 1,
          "controller_version": "0.2.0",
          "build_channel": "developer",
          "pid": 42
        }
        """.utf8)
        XCTAssertEqual(runningControllerVersion(fromStatusOutput: status), "0.2.0")
        XCTAssertEqual(runningControllerVersion(fromStatusOutput: Data(#"{"controller_version":"dev"}"#.utf8)), "dev")
        for bad in ["", "[]", "{}", #"{"controller_version":1}"#, #"{"controller_version":"0.2.0\nx"}"#,
                    #"{"controller_version":"$(id)"}"#, #"{"controller_version":""}"#, "not json"] {
            XCTAssertNil(runningControllerVersion(fromStatusOutput: Data(bad.utf8)), bad)
        }
        XCTAssertNil(runningControllerVersion(fromStatusOutput: Data(repeating: 0x20, count: 70_000)))
    }
}
