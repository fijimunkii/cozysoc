import CozySOCCore
import Foundation

/// The `cozysoc web --parent-pipe` child process behind "Open Cozy SOC". The
/// app starts at most one and keeps the write end of its standard input:
///
/// - Every Open asks the running child for a fresh one-time sign-in URL by
///   writing `new-bootstrap`, so a browser that restarted, or a different
///   browser or profile, can always sign in. Tabs that already have a session
///   keep it.
/// - When the app goes away for any reason, including a crash or Force Quit,
///   the kernel closes that pipe and the child exits on end of input.
///
/// The controller itself runs under launchd and is not affected.
@MainActor
final class WebSession {
    nonisolated static let startTimeout = 20.0
    nonisolated static let requestTimeout = 10.0

    private let executable: String
    private let uiDirectory: String?
    private var child: Child?

    private struct Child {
        let process: ProcessBox
        let input: FileHandle
        let monitor: WebOutputMonitor
    }

    init(executable: String, uiDirectory: String?) {
        self.executable = executable
        self.uiDirectory = uiDirectory
    }

    /// Returns a URL that signs the browser in.
    func urlToOpen() async throws -> URL {
        if let child, child.process.process.isRunning, !child.monitor.hasExited {
            let input = InputBox(child.input)
            do {
                return try await child.monitor.waitForURL(timeout: Self.requestTimeout) {
                    try input.handle.write(contentsOf: Data(WebOutputMonitor.request.utf8))
                }
            } catch {
                // A child that cannot answer is replaced below.
                stop()
            }
        }
        stop()
        return try await start()
    }

    private func start() async throws -> URL {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executable)
        var arguments = ["web", "--parent-pipe"]
        if let uiDirectory {
            arguments += ["--ui-dir", uiDirectory]
        }
        process.arguments = arguments
        let inputPipe = Pipe()
        let stdoutPipe = Pipe()
        let stderrPipe = Pipe()
        process.standardInput = inputPipe
        process.standardOutput = stdoutPipe
        process.standardError = stderrPipe
        let monitor = WebOutputMonitor()
        stdoutPipe.fileHandleForReading.readabilityHandler = { handle in
            let chunk = handle.availableData
            if chunk.isEmpty {
                handle.readabilityHandler = nil
                return
            }
            // Keep draining so the child never blocks on a full pipe.
            monitor.consumeStdout(chunk)
        }
        stderrPipe.fileHandleForReading.readabilityHandler = { handle in
            let chunk = handle.availableData
            if chunk.isEmpty {
                handle.readabilityHandler = nil
                return
            }
            monitor.consumeStderr(chunk)
        }
        process.terminationHandler = { finished in
            monitor.processExited(status: finished.terminationStatus)
        }
        let box = ProcessBox(process)
        // Recorded before the child runs, so Quit, a timeout or a failed start
        // always stops it.
        child = Child(process: box, input: inputPipe.fileHandleForWriting, monitor: monitor)
        do {
            return try await monitor.waitForURL(timeout: Self.startTimeout, onTimeout: { box.process.terminate() }) {
                try box.process.run()
                // The child holds its own copy of the read end.
                try? inputPipe.fileHandleForReading.close()
            }
        } catch {
            stop()
            throw error
        }
    }

    /// Stops the child, if any: closes its input, sends SIGTERM, then SIGKILL
    /// after two seconds.
    func stop() {
        guard let child else {
            return
        }
        self.child = nil
        try? child.input.close()
        let process = child.process.process
        guard process.isRunning else {
            return
        }
        process.terminate()
        let deadline = Date().addingTimeInterval(2)
        while process.isRunning && Date() < deadline {
            usleep(50_000)
        }
        if process.isRunning {
            kill(process.processIdentifier, SIGKILL)
        }
    }
}

/// FileHandle is not Sendable; the request is written from the monitor's
/// trigger, once per Open, while the app holds the session.
final class InputBox: @unchecked Sendable {
    let handle: FileHandle
    init(_ handle: FileHandle) { self.handle = handle }
}
