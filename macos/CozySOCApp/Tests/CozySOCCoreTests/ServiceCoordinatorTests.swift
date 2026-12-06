import CozySOCCore
import XCTest

final class TurnOnTests: XCTestCase {
    func testRegistersWithoutAskingWhenNoDeveloperInstallExists() async {
        let h = Harness(status: .notRegistered, loaded: false, install: nil)
        let asked = CallLog()
        let outcome = await h.coordinator.turnOn { _ in asked.add("asked"); return true }
        XCTAssertEqual(outcome, .registered(status: .enabled, replacedDeveloperInstall: false))
        XCTAssertEqual(h.log.all, ["register"])
        XCTAssertEqual(asked.all, [])
    }

    func testReportsWhenMacOSNeedsApproval() async {
        let h = Harness(status: .notFound, loaded: false, install: nil)
        h.agent.statusAfterRegister = .requiresApproval
        let outcome = await h.coordinator.turnOn { _ in true }
        XCTAssertEqual(outcome, .registered(status: .requiresApproval, replacedDeveloperInstall: false))
        XCTAssertTrue(outcome.dialog.message.contains("Login Items"))
    }

    func testVersionMismatchRefusesBeforeTouchingAnything() async {
        var h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.versionOutput = "cozysoc 0.2.0 (14)\n"
        let asked = CallLog()
        let outcome = await h.coordinator.turnOn { _ in asked.add("asked"); return true }
        guard case .refusedVersion(let reason) = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertTrue(reason.contains("Nothing was registered"))
        XCTAssertEqual(h.log.all, [])
        XCTAssertEqual(asked.all, [])
    }

    func testUnreadableVersionRefuses() async {
        var h = Harness(status: .notRegistered, loaded: false, install: nil)
        h.versionError = SimpleError("cozysoc version exited 1")
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .refusedVersion = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual(h.log.all, [])
    }

    func testRefusesAnUnknownJobWithTheSameLabel() async {
        let h = Harness(status: .notRegistered, loaded: true, install: nil)
        let outcome = await h.coordinator.turnOn { _ in true }
        XCTAssertEqual(outcome, .refusedUnknownJob)
        XCTAssertEqual(h.log.all, [])
    }

    func testRefusesWhenTheDeveloperPlistCannotBeChecked() async {
        let h = Harness(status: .notRegistered, loaded: true, install: nil)
        h.plist.inspectError = SimpleError("is not a regular file")
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .refusedDeveloperPlist(let reason) = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertTrue(reason.contains("Nothing was changed"))
        XCTAssertEqual(h.log.all, [])
    }

    // MARK: Migration from a developer install

    func testMigrationAsksAndDeclineChangesNothing() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        let asked = CallLog()
        let outcome = await h.coordinator.turnOn { install in
            asked.add(install.path)
            return false
        }
        XCTAssertEqual(outcome, .declined)
        XCTAssertEqual(asked.all, [Harness.developerInstall.path])
        XCTAssertEqual(h.log.all, [])
        XCTAssertNotNil(h.plist.install)
    }

    func testMigrationSuccessRunsEveryStepInOrder() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.launchd.pollsBeforeUnload = 3
        let outcome = await h.coordinator.turnOn { _ in true }
        XCTAssertEqual(outcome, .registered(status: .enabled, replacedDeveloperInstall: true))
        XCTAssertEqual(h.log.all, ["bootout", "remove-plist", "register"])
        XCTAssertNil(h.plist.install)
        XCTAssertFalse(h.launchd.loaded)
        XCTAssertGreaterThanOrEqual(h.launchd.queries, 4, "waited until launchd confirmed the stop")
        XCTAssertTrue(outcome.dialog.message.contains("enter it again"), "says credentials may need re-entering")
    }

    func testMigrationPromptMentionsCredentialsAndStateDirectory() {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        let same = h.coordinator.replacementPrompt(for: Harness.developerInstall)
        XCTAssertTrue(same.contains("enter them again"))
        XCTAssertTrue(same.contains("keeps using /Users/person/Library/Application Support/cozysoc"))

        let other = h.coordinator.replacementPrompt(for: DeveloperInstall(path: Harness.developerInstall.path, stateDirectory: "/Volumes/x/state"))
        XCTAssertTrue(other.contains("/Volumes/x/state"))
        XCTAssertTrue(other.contains("starts without that directory's devices"))
    }

    func testMigrationFailsAtBootout() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.launchd.bootoutError = SimpleError("launchctl could not run")
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .failed(.bootout, _, let remaining) = outcome else {
            return XCTFail("\(outcome)")
        }
        // A failed bootout may still have taken effect.
        XCTAssertFalse(remaining.contains("Nothing was changed"))
        XCTAssertTrue(remaining.contains("may be stopping"))
        XCTAssertEqual(h.log.all, ["bootout"])
        XCTAssertNotNil(h.plist.install)
    }

    func testMigrationFailsWhenLaunchdDoesNotConfirmTheStop() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.launchd.stuck = true
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .failed(.confirmStopped, _, let remaining) = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertTrue(remaining.contains("still at"))
        XCTAssertTrue(remaining.contains("may be stopping"))
        XCTAssertFalse(remaining.contains("Nothing was changed"))
        XCTAssertEqual(h.log.all, ["bootout"], "kept the plist and registered nothing")
        XCTAssertNotNil(h.plist.install)
    }

    func testMigrationFailsWhenLaunchdCannotBeAsked() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.launchd.queryError = SimpleError("launchctl did not finish")
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .failed(.confirmStopped, _, _) = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual(h.log.all, ["bootout"])
    }

    func testMigrationFailsAtRemovingThePlist() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.plist.removeError = SimpleError("permission denied")
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .failed(.removePlist, _, let remaining) = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertTrue(remaining.contains("next login"))
        XCTAssertEqual(h.log.all, ["bootout", "remove-plist"])
    }

    func testMigrationFailsAtRegistration() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.agent.registerError = SimpleError("Operation not permitted")
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .failed(.register, let detail, let remaining) = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual(detail, "Operation not permitted")
        XCTAssertTrue(remaining.contains("no Cozy SOC service is registered now"))
        XCTAssertTrue(remaining.contains("cozysoc service install"))
        XCTAssertEqual(h.log.all, ["bootout", "remove-plist", "register"])
    }

    func testMigrationRetriesARefusedRegistrationUntilMacOSAccepts() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.agent.registerErrors = [registrationRefusal, registrationRefusal]
        let outcome = await h.coordinator.turnOn { _ in true }
        XCTAssertEqual(outcome, .registered(status: .enabled, replacedDeveloperInstall: true))
        XCTAssertEqual(h.log.all, ["bootout", "remove-plist", "register", "register", "register"])
        XCTAssertEqual(h.sleeper.all.filter { $0 == 5 }, [5, 5], "waited the retry interval between attempts")
    }

    func testMigrationStopsRetryingARefusedRegistrationAtTheBound() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.agent.registerError = registrationRefusal
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .failed(.register, _, let remaining) = outcome else {
            return XCTFail("\(outcome)")
        }
        // A 20-second bound at 5-second intervals: one attempt and four retries.
        XCTAssertEqual(h.log.all, ["bootout", "remove-plist"] + Array(repeating: "register", count: 5))
        XCTAssertEqual(h.sleeper.all.filter { $0 == 5 }.count, 4)
        XCTAssertTrue(remaining.contains("for 20 seconds"))
        XCTAssertTrue(remaining.contains("no Cozy SOC service is registered now"))
        XCTAssertTrue(remaining.contains("/Users/person/Library/Application Support/cozysoc is unchanged"))
        XCTAssertTrue(remaining.contains("wait a minute and choose Turn On again"))
        XCTAssertTrue(remaining.contains("Login Items & Extensions"))
        XCTAssertTrue(remaining.contains("cozysoc service install"))
        XCTAssertTrue(outcome.dialog.message.hasPrefix("The background service could not be registered"))
    }

    func testMigrationRetryBoundCountsTimeAsleep() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.agent.registerError = registrationRefusal
        h.sleeper.asleepOnFirstWait = 600
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .failed(.register, _, let remaining) = outcome else {
            return XCTFail("\(outcome)")
        }
        // Waking past the deadline ends the retries without another attempt,
        // and the message gives the real time waited.
        XCTAssertEqual(h.log.all, ["bootout", "remove-plist", "register"])
        XCTAssertTrue(remaining.contains("for 605 seconds"), remaining)
    }

    func testFailedRegistrationIsNotReportedWhenTheAgentIsRegisteredAnyway() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.agent.registerErrors = [registrationRefusal]
        h.agent.registerError = NSError(domain: "SMAppServiceErrorDomain", code: 12)
        // The first refusal leaves it unregistered; the second call fails
        // because another copy registered it.
        h.sleeper.afterWait = { [agent = h.agent] in agent.statusAfterFailedRegister = .enabled }
        let outcome = await h.coordinator.turnOn { _ in true }
        XCTAssertEqual(outcome, .registered(status: .enabled, replacedDeveloperInstall: true))
        XCTAssertEqual(h.log.all, ["bootout", "remove-plist", "register", "register"])
    }

    func testWakingPastTheDeadlineStillNoticesARegistrationMadeMeanwhile() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.agent.registerError = registrationRefusal
        h.sleeper.asleepOnFirstWait = 600
        h.sleeper.afterWait = { [agent = h.agent] in agent.currentStatus = .enabled }
        let outcome = await h.coordinator.turnOn { _ in true }
        XCTAssertEqual(outcome, .registered(status: .enabled, replacedDeveloperInstall: true))
        XCTAssertEqual(h.log.all, ["bootout", "remove-plist", "register"], "no attempt after the deadline")
    }

    func testALongStateDirectoryIsNeverShownAsATruncatedCommand() async {
        let long = "/Volumes/x/" + String(repeating: "deep dir/", count: 20) + "state"
        let odd = "/Volumes/x/line\nbreak"
        let separator = "/Volumes/x/line\u{2028}break"
        for (dir, wantsCommand) in [(long, true), (odd, false), (separator, false)] {
            let h = Harness(status: .notRegistered, loaded: true, install: DeveloperInstall(path: Harness.developerInstall.path, stateDirectory: dir))
            h.agent.registerError = registrationRefusal
            let outcome = await h.coordinator.turnOn { _ in true }
            guard case .failed(.register, _, let remaining) = outcome else {
                return XCTFail("\(outcome)")
            }
            if wantsCommand {
                XCTAssertTrue(remaining.contains("`cozysoc service install --state-dir " + shellQuote(dir) + "`"), remaining)
                XCTAssertTrue(remaining.contains("Your data in \(dir) is unchanged"), remaining)
            } else {
                XCTAssertTrue(remaining.contains("`cozysoc service install --state-dir` followed by that directory"), remaining)
                XCTAssertTrue(remaining.contains("Your data in the developer service's state directory is unchanged"), remaining)
                XCTAssertFalse(remaining.contains("/Volumes/x/line"), "never names a cut-off path")
            }
        }
    }

    func testRegistrationFailureNamesTheDeveloperStateDirectory() async {
        let install = DeveloperInstall(path: Harness.developerInstall.path, stateDirectory: "/Volumes/x/my state")
        for error: Error in [registrationRefusal, SimpleError("Invalid argument")] {
            let h = Harness(status: .notRegistered, loaded: true, install: install)
            h.agent.registerError = error
            let outcome = await h.coordinator.turnOn { _ in true }
            guard case .failed(.register, _, let remaining) = outcome else {
                return XCTFail("\(outcome)")
            }
            XCTAssertTrue(remaining.contains("Your data in /Volumes/x/my state is unchanged"), remaining)
            XCTAssertTrue(remaining.contains("`cozysoc service install --state-dir '/Volumes/x/my state'`"), remaining)
        }
    }

    func testMigrationDoesNotRetryOtherRegistrationErrors() async {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.agent.registerError = NSError(domain: NSPOSIXErrorDomain, code: Int(EINVAL))
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .failed(.register, _, let remaining) = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual(h.log.all, ["bootout", "remove-plist", "register"])
        XCTAssertFalse(remaining.contains("kept refusing"))
    }

    func testRefusedRegistrationWithoutMigrationIsNotRetried() async {
        let h = Harness(status: .notRegistered, loaded: false, install: nil)
        h.agent.registerError = registrationRefusal
        let outcome = await h.coordinator.turnOn { _ in true }
        guard case .failed(.register, _, let remaining) = outcome else {
            return XCTFail("\(outcome)")
        }
        XCTAssertEqual(h.log.all, ["register"])
        XCTAssertEqual(h.sleeper.all, [])
        XCTAssertTrue(remaining.contains("wait a minute and choose Turn On again"))
        XCTAssertTrue(remaining.contains("Login Items & Extensions"))
    }

    func testMigrationPromptWarnsWhenTheDeveloperLoginItemIsSwitchedOff() {
        let h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        XCTAssertFalse(h.coordinator.replacementPrompt(for: Harness.developerInstall).contains("switched off"))
        var off = Harness.developerInstall
        off.loginItemSwitchedOff = true
        let prompt = h.coordinator.replacementPrompt(for: off)
        XCTAssertTrue(prompt.contains("Login Items shows the developer service as switched off"))
        XCTAssertTrue(prompt.contains("about a minute"))
        XCTAssertTrue(prompt.contains("up to 20 seconds"))
    }

    func testRegistrationRefusalIsOnlyPOSIXEPERM() {
        XCTAssertTrue(isRegistrationRefusal(registrationRefusal))
        XCTAssertFalse(isRegistrationRefusal(NSError(domain: NSPOSIXErrorDomain, code: Int(EACCES))))
        XCTAssertFalse(isRegistrationRefusal(NSError(domain: NSCocoaErrorDomain, code: Int(EPERM))))
        XCTAssertFalse(isRegistrationRefusal(SimpleError("Operation not permitted")))
    }

    func testRegistrationFailureWithoutMigration() async {
        let h = Harness(status: .notRegistered, loaded: false, install: nil)
        h.agent.registerError = SimpleError("Invalid argument")
        let outcome = await h.coordinator.turnOn { _ in true }
        XCTAssertEqual(outcome, .failed(step: .register, detail: "Invalid argument", remaining: "No Cozy SOC service is registered."))
    }
}

final class TurnOffTests: XCTestCase {
    func testUnregistersAndConfirmsTheStop() async {
        let h = Harness(status: .enabled, loaded: true, install: nil)
        h.launchd.pollsBeforeUnload = 2
        let outcome = await h.coordinator.turnOff()
        XCTAssertEqual(outcome, .stopped)
        XCTAssertEqual(h.log.all, ["unregister"])
        XCTAssertFalse(h.launchd.loaded)
    }

    func testUnregisterFailureLeavesItRegistered() async {
        let h = Harness(status: .enabled, loaded: true, install: nil)
        h.agent.unregisterError = SimpleError("Operation not permitted")
        guard case .failed(_, let remaining) = await h.coordinator.turnOff() else {
            return XCTFail()
        }
        XCTAssertTrue(remaining.contains("still registered"))
    }

    func testStopNotConfirmed() async {
        let h = Harness(status: .enabled, loaded: true, install: nil)
        h.launchd.stuck = true
        guard case .failed(_, let remaining) = await h.coordinator.turnOff() else {
            return XCTFail()
        }
        XCTAssertTrue(remaining.contains("may still be running"))
    }

    func testDeveloperInstallWithTheSameLabelIsReportedNotConfirmed() async {
        let h = Harness(status: .enabled, loaded: true, install: Harness.developerInstall)
        h.launchd.stuck = true
        let outcome = await h.coordinator.turnOff()
        XCTAssertEqual(outcome, .unregisteredDeveloperInstallRemains(path: Harness.developerInstall.path))
        XCTAssertEqual(h.launchd.queries, 0, "launchd's view of the shared label says nothing about the app's controller")
    }
}

final class UninstallTests: XCTestCase {
    func testUninstallStopsExplainsAndOffersTheExactEraseCommand() async {
        let h = Harness(status: .enabled, loaded: true, install: nil)
        let report = await h.coordinator.uninstall()
        XCTAssertTrue(report.stopped)
        XCTAssertEqual(h.log.all, ["unregister"])
        XCTAssertEqual(
            report.eraseCommand,
            "'/Applications/Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc' service erase-data --state-dir '/Users/person/Library/Application Support/cozysoc'"
        )
        let text = report.paragraphs.joined(separator: "\n")
        for kept in ["/Users/person/Library/Application Support/cozysoc", "/Users/person/Library/Logs/cozysoc", "login keychain", "Backups you saved", "Trash", "--logs", "Login Items"] {
            XCTAssertTrue(text.contains(kept), kept)
        }
    }

    func testUninstallWhenAlreadyOffStillConfirmsWithLaunchd() async {
        let h = Harness(status: .notRegistered, loaded: false, install: nil)
        let report = await h.coordinator.uninstall()
        XCTAssertTrue(report.stopped)
        XCTAssertEqual(h.log.all, [], "nothing to unregister")
        XCTAssertGreaterThan(h.launchd.queries, 0)
        XCTAssertNotNil(report.eraseCommand)
    }

    func testUninstallFailureWithholdsEraseAndTrash() async {
        let h = Harness(status: .enabled, loaded: true, install: nil)
        h.agent.unregisterError = SimpleError("Operation not permitted")
        let report = await h.coordinator.uninstall()
        XCTAssertFalse(report.stopped)
        XCTAssertNil(report.eraseCommand)
        XCTAssertTrue(report.paragraphs.joined().contains("Do not move the app to the Trash yet"))
    }

    func testUninstallStopNotConfirmed() async {
        let h = Harness(status: .requiresApproval, loaded: true, install: nil)
        h.launchd.stuck = true
        let report = await h.coordinator.uninstall()
        XCTAssertFalse(report.stopped)
        XCTAssertNil(report.eraseCommand)
    }

    func testUninstallWithDeveloperInstallPointsAtItsUninstall() async {
        let h = Harness(status: .enabled, loaded: true, install: Harness.developerInstall)
        let report = await h.coordinator.uninstall()
        XCTAssertFalse(report.stopped)
        XCTAssertNil(report.eraseCommand, "erase-data refuses while any service is registered")
        XCTAssertTrue(report.paragraphs.joined().contains("cozysoc service uninstall"))
        XCTAssertNotNil(h.plist.install, "the app never removes a developer install during uninstall")
    }
}

final class HelperTests: XCTestCase {
    func testShellQuote() {
        XCTAssertEqual(shellQuote("/plain/path"), "/plain/path")
        XCTAssertEqual(shellQuote("/with space"), "'/with space'")
        XCTAssertEqual(shellQuote("/it's"), "'/it'\\''s'")
        XCTAssertEqual(shellQuote(""), "''")
        // An apostrophe with a combining accent is still a shell quote.
        XCTAssertEqual(shellQuote("/O'\u{301}Brien").unicodeScalars.map(\.value), "'/O'\\''\u{301}Brien'".unicodeScalars.map(\.value))
    }

    func testDisplayLineKeepsOnePrintableBoundedLine() {
        XCTAssertEqual(displayLine("first\nsecond"), "first")
        XCTAssertEqual(displayLine("a\u{1b}[31mb"), "a[31mb")
        XCTAssertEqual(displayLine(""), "no message")
        XCTAssertEqual(displayLine(String(repeating: "x", count: 300)).count, 201)
    }

    func testDeveloperPlistStateDirectory() throws {
        let plist: [String: Any] = ["Label": "com.cozysoc.controller", "ProgramArguments": ["/x/cozysoc", "serve", "--state-dir", "/state", "--log-file", "/log"]]
        let data = try PropertyListSerialization.data(fromPropertyList: plist, format: .xml, options: 0)
        XCTAssertEqual(DeveloperInstall.stateDirectory(fromPlist: data), "/state")
        XCTAssertNil(DeveloperInstall.stateDirectory(fromPlist: Data("not a plist".utf8)))
    }

    func testServicePaths() {
        let paths = ServicePaths(home: "/Users/person")
        XCTAssertEqual(paths.developerPlist, "/Users/person/Library/LaunchAgents/com.cozysoc.controller.plist")
        XCTAssertEqual(paths.stateDirectory, "/Users/person/Library/Application Support/cozysoc")
        XCTAssertEqual(paths.logDirectory, "/Users/person/Library/Logs/cozysoc")
    }
}

final class TranslocationTests: XCTestCase {
    func testDetectsTranslocatedPaths() {
        XCTAssertTrue(AppLocation.isTranslocated(bundlePath: "/private/var/folders/ab/xyz/T/AppTranslocation/0A1B2C3D-0000-1111-2222-333344445555/d/Cozy SOC.app"))
        XCTAssertFalse(AppLocation.isTranslocated(bundlePath: "/Applications/Cozy SOC.app"))
        XCTAssertFalse(AppLocation.isTranslocated(bundlePath: "/Users/person/Downloads/Cozy SOC.app"))
        XCTAssertFalse(AppLocation.isTranslocated(bundlePath: "/Users/person/AppTranslocationNotes/Cozy SOC.app"))
    }

    func testTranslocatedAppRefusesTurnOnBeforeAnything() async {
        var h = Harness(status: .notRegistered, loaded: true, install: Harness.developerInstall)
        h.mustMoveToApplications = true
        let asked = CallLog()
        let outcome = await h.coordinator.turnOn { _ in asked.add("asked"); return true }
        XCTAssertEqual(outcome, .refusedLocation)
        XCTAssertEqual(h.log.all, [])
        XCTAssertEqual(asked.all, [])
        XCTAssertTrue(outcome.dialog.message.contains("Applications folder"))
    }

    func testTranslocatedMenuOffersNoTurnOn() {
        let model = serviceMenuModel(status: .notRegistered, developerInstallPresent: false, mustMoveToApplications: true)
        XCTAssertEqual(model.actions, [])
        XCTAssertTrue(model.notes.contains(AppLocation.moveToApplicationsAdvice))
        // Turning off stays possible.
        XCTAssertEqual(serviceMenuModel(status: .enabled, developerInstallPresent: false, mustMoveToApplications: true).actions, [.turnOff])
    }

    func testTranslocatedUninstallStopsButWithholdsTheEraseCommand() async {
        var h = Harness(status: .enabled, loaded: true, install: nil)
        h.mustMoveToApplications = true
        let report = await h.coordinator.uninstall()
        XCTAssertTrue(report.stopped)
        XCTAssertEqual(h.log.all, ["unregister"])
        XCTAssertNil(report.eraseCommand)
        XCTAssertTrue(report.paragraphs.joined().contains("Applications folder"))
    }
}

final class UninstallWordingTests: XCTestCase {
    func testNotRegisteredPathDoesNotClaimARemoval() async {
        let h = Harness(status: .notRegistered, loaded: true, install: nil)
        h.launchd.stuck = true
        let report = await h.coordinator.uninstall()
        XCTAssertFalse(report.stopped)
        let text = report.paragraphs.joined(separator: " ")
        XCTAssertFalse(text.contains("registration was removed"))
        XCTAssertTrue(text.contains("was not registered"))
        XCTAssertEqual(h.log.all, [])
    }

    func testRegisteredPathSaysTheRegistrationWasRemoved() async {
        let h = Harness(status: .enabled, loaded: true, install: nil)
        h.launchd.stuck = true
        let report = await h.coordinator.uninstall()
        XCTAssertTrue(report.paragraphs.joined(separator: " ").contains("registration was removed"))
    }
}
