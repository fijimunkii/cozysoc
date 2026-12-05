import CozySOCCore
import XCTest

final class QuitGateTests: XCTestCase {
    func testQuitsAtOnceWhenIdle() {
        var gate = QuitGate()
        XCTAssertEqual(gate.requestTermination(), .now)
        XCTAssertNil(gate.operation)
    }

    func testQuitsAtOnceWhileOnlyAQuestionIsOpen() {
        var gate = QuitGate()
        gate.begin(.turningOn)
        XCTAssertTrue(gate.askPerson())
        XCTAssertEqual(gate.phase, .waitingForPerson(.turningOn))
        // Logout while the replacement question is on screen: nothing has
        // changed yet, so the operation is abandoned.
        XCTAssertEqual(gate.requestTermination(), .now)
        XCTAssertFalse(gate.terminationPending)
    }

    func testDefersWhileAStepRunsAndAnswersWhenItFinishes() {
        var gate = QuitGate()
        gate.begin(.turningOff)
        guard case .later(let id) = gate.requestTermination() else {
            return XCTFail("a running step did not defer the quit")
        }
        XCTAssertTrue(gate.terminationPending)
        XCTAssertTrue(gate.finish(), "the finished step answers the deferred quit")
        XCTAssertEqual(gate.phase, .idle)
        XCTAssertFalse(gate.boundElapsed(id: id), "the bound timer must not answer twice")
    }

    func testAStepThatFinishesWithoutAQuitDoesNotAnswer() {
        var gate = QuitGate()
        gate.begin(.uninstalling)
        XCTAssertFalse(gate.finish())
        XCTAssertEqual(gate.requestTermination(), .now)
    }

    func testTheBoundAnswersAStepThatRunsTooLong() {
        var gate = QuitGate()
        gate.begin(.turningOn)
        guard case .later(let id) = gate.requestTermination() else {
            return XCTFail()
        }
        XCTAssertTrue(gate.boundElapsed(id: id))
        XCTAssertFalse(gate.terminationPending)
        // The step finishing later does not answer again.
        XCTAssertFalse(gate.finish())
        XCTAssertGreaterThanOrEqual(QuitGate.stepBound, 30, "covers the launchd stop poll")
    }

    func testAnOldBoundTimerDoesNotAnswerALaterQuit() {
        var gate = QuitGate()
        gate.begin(.turningOn)
        guard case .later(let first) = gate.requestTermination() else {
            return XCTFail()
        }
        XCTAssertTrue(gate.finish())
        gate.begin(.turningOff)
        guard case .later(let second) = gate.requestTermination() else {
            return XCTFail()
        }
        XCTAssertNotEqual(first, second)
        XCTAssertFalse(gate.boundElapsed(id: first))
        XCTAssertTrue(gate.boundElapsed(id: second))
    }

    func testNoQuestionIsAskedOnceAQuitIsWaiting() {
        var gate = QuitGate()
        gate.begin(.turningOn)
        _ = gate.requestTermination()
        XCTAssertFalse(gate.askPerson(), "the step treats the question as declined")
        XCTAssertEqual(gate.phase, .running(.turningOn))
    }

    func testAnsweringReturnsToRunning() {
        var gate = QuitGate()
        gate.begin(.turningOn)
        XCTAssertTrue(gate.askPerson())
        gate.personAnswered()
        XCTAssertEqual(gate.phase, .running(.turningOn))
        guard case .later = gate.requestTermination() else {
            return XCTFail("the step after the answer must defer a quit")
        }
    }
}

final class AppLocationTests: XCTestCase {
    func testMountedAndReadOnlyVolumesMustMove() {
        XCTAssertTrue(AppLocation.mustMoveToApplications(bundlePath: "/Volumes/Cozy SOC/Cozy SOC.app", volumeIsReadOnly: false))
        XCTAssertTrue(AppLocation.mustMoveToApplications(bundlePath: "/Volumes/External/Applications/Cozy SOC.app", volumeIsReadOnly: false))
        XCTAssertTrue(AppLocation.mustMoveToApplications(bundlePath: "/Applications/Cozy SOC.app", volumeIsReadOnly: true))
        XCTAssertTrue(AppLocation.mustMoveToApplications(bundlePath: "/private/var/folders/ab/T/AppTranslocation/X/d/Cozy SOC.app", volumeIsReadOnly: false))
        XCTAssertFalse(AppLocation.mustMoveToApplications(bundlePath: "/Applications/Cozy SOC.app", volumeIsReadOnly: false))
        XCTAssertFalse(AppLocation.mustMoveToApplications(bundlePath: "/Users/person/Applications/Cozy SOC.app", volumeIsReadOnly: false))
        XCTAssertFalse(AppLocation.mustMoveToApplications(bundlePath: "/Users/person/Volumes/Cozy SOC.app", volumeIsReadOnly: false))
        XCTAssertFalse(AppLocation.isOnMountedVolume(bundlePath: "/Volumes"))
    }

    func testDiskImageRefusesTurnOnWithTheMoveMessage() async {
        var h = Harness(status: .notRegistered, loaded: false, install: nil)
        h.mustMoveToApplications = AppLocation.mustMoveToApplications(bundlePath: "/Volumes/Cozy SOC/Cozy SOC.app", volumeIsReadOnly: true)
        let outcome = await h.coordinator.turnOn { _ in true }
        XCTAssertEqual(outcome, .refusedLocation)
        XCTAssertEqual(h.log.all, [])
        XCTAssertTrue(outcome.dialog.message.contains("disk image"))
        XCTAssertTrue(outcome.dialog.message.contains("Applications folder"))
    }
}
