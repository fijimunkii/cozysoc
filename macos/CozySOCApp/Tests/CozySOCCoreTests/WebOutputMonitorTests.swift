import CozySOCCore
import XCTest

final class WebOutputMonitorTests: XCTestCase {
    let first = "cozysoc web ready: http://127.0.0.1:50001/#bootstrap=\(String(repeating: "a", count: 43))\n"
    let second = "cozysoc web ready: http://127.0.0.1:50001/#bootstrap=\(String(repeating: "b", count: 43))\n"

    func testStartThenEveryRequestGetsItsOwnFreshURL() async throws {
        let monitor = WebOutputMonitor()
        let first = first, second = second
        let url1 = try await monitor.waitForURL(timeout: 5) {
            monitor.consumeStdout(Data("starting\n".utf8))
            monitor.consumeStdout(Data(first.utf8))
        }
        XCTAssertTrue(url1.absoluteString.hasSuffix(String(repeating: "a", count: 43)))
        let sent = CallLog()
        let url2 = try await monitor.waitForURL(timeout: 5) {
            sent.add(WebOutputMonitor.request)
            monitor.consumeStdout(Data(second.utf8))
        }
        XCTAssertEqual(sent.all, ["new-bootstrap\n"])
        XCTAssertTrue(url2.absoluteString.hasSuffix(String(repeating: "b", count: 43)))
    }

    func testAnUnrequestedURLIsNotHandedToALaterRequest() async throws {
        let monitor = WebOutputMonitor()
        let second = second
        monitor.consumeStdout(Data(first.utf8))
        let url = try await monitor.waitForURL(timeout: 5) {
            monitor.consumeStdout(Data(second.utf8))
        }
        XCTAssertTrue(url.absoluteString.hasSuffix(String(repeating: "b", count: 43)))
    }

    func testTriggerFailure() async {
        let monitor = WebOutputMonitor()
        do {
            _ = try await monitor.waitForURL(timeout: 5) { throw SimpleError("Broken pipe") }
            XCTFail("no error")
        } catch {
            XCTAssertTrue("\(error)".contains("Broken pipe"))
        }
    }

    func testTimeoutRunsTheTimeoutAction() async {
        let monitor = WebOutputMonitor()
        let timedOut = CallLog()
        do {
            _ = try await monitor.waitForURL(timeout: 0.05, onTimeout: { timedOut.add("terminate") }) {}
            XCTFail("no error")
        } catch {
            XCTAssertTrue("\(error)".contains("did not print an address"))
        }
        XCTAssertEqual(timedOut.all, ["terminate"])
    }

    func testAnAnswerBeforeTheDeadlineDoesNotRunTheTimeoutAction() async throws {
        let monitor = WebOutputMonitor()
        let timedOut = CallLog()
        let first = first
        _ = try await monitor.waitForURL(timeout: 0.05, onTimeout: { timedOut.add("terminate") }) {
            monitor.consumeStdout(Data(first.utf8))
        }
        try await Task.sleep(nanoseconds: 150_000_000)
        XCTAssertEqual(timedOut.all, [])
    }

    func testExitFailsTheWaitWithStderrAndEveryLaterOne() async {
        let monitor = WebOutputMonitor()
        do {
            _ = try await monitor.waitForURL(timeout: 5) {
                monitor.consumeStderr(Data("noise\nbuilt UI is missing index.html\n".utf8))
                monitor.processExited(status: 1)
            }
            XCTFail("no error")
        } catch {
            XCTAssertEqual("\(error)", "cozysoc web exited with status 1: built UI is missing index.html")
        }
        XCTAssertTrue(monitor.hasExited)
        do {
            _ = try await monitor.waitForURL(timeout: 5) {}
            XCTFail("no error")
        } catch {
            XCTAssertTrue("\(error)".contains("exited"))
        }
    }
}
