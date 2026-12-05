import CozySOCCore
import Foundation

/// The `cozysoc web` child process behind "Open Cozy SOC". The app starts at
/// most one, reuses it while it runs and stops it when the app quits. The
/// controller itself runs under launchd and is not affected.
@MainActor
final class WebSession {
    nonisolated static let startTimeout = 20.0

    private let executable: String
    private let uiDirectory: String?
    private var process: Process?
    private var readyURL: URL?

    init(executable: String, uiDirectory: String?) {
        self.executable = executable
        self.uiDirectory = uiDirectory
    }

    /// Returns the URL to open. A new process gives its one-time URL. A
    /// running one gives its origin: the browser already used the one-time
    /// value and holds the session cookie.
    func urlToOpen(newSession: Bool) async throws -> URL {
        if newSession {
            stop()
        }
        if let process, process.isRunning, let readyURL, let origin = WebReadyURLParser.origin(of: readyURL) {
            return origin
        }
        stop()
        return try await start()
    }

    private func start() async throws -> URL {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executable)
        var arguments = ["web"]
        if let uiDirectory {
            arguments += ["--ui-dir", uiDirectory]
        }
        process.arguments = arguments
        process.standardInput = FileHandle.nullDevice
        let stdoutPipe = Pipe()
        let stderrPipe = Pipe()
        process.standardOutput = stdoutPipe
        process.standardError = stderrPipe
        let state = WebStartState()

        let url: URL = try await withCheckedThrowingContinuation { continuation in
            state.install(continuation)
            stdoutPipe.fileHandleForReading.readabilityHandler = { handle in
                let chunk = handle.availableData
                if chunk.isEmpty {
                    handle.readabilityHandler = nil
                    return
                }
                // Keep draining after the URL so the child never blocks on a
                // full pipe.
                state.consumeStdout(chunk)
            }
            stderrPipe.fileHandleForReading.readabilityHandler = { handle in
                let chunk = handle.availableData
                if chunk.isEmpty {
                    handle.readabilityHandler = nil
                    return
                }
                state.consumeStderr(chunk)
            }
            process.terminationHandler = { finished in
                state.fail("cozysoc web exited with status \(finished.terminationStatus) before it was ready")
            }
            do {
                try process.run()
            } catch {
                state.fail("cozysoc web could not start: \(describe(error))")
                return
            }
            let box = ProcessBox(process)
            DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + Self.startTimeout) {
                if state.fail("cozysoc web did not print its address within \(Int(Self.startTimeout)) seconds") {
                    box.process.terminate()
                }
            }
        }
        self.process = process
        self.readyURL = url
        return url
    }

    /// Stops the web process, if any: SIGTERM, then SIGKILL after two seconds.
    func stop() {
        guard let process else {
            return
        }
        self.process = nil
        self.readyURL = nil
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

/// Shared between the pipe handlers, the termination handler and the
/// deadline. The continuation is resumed exactly once.
final class WebStartState: @unchecked Sendable {
    private let lock = NSLock()
    private var parser = WebReadyURLParser()
    private var continuation: CheckedContinuation<URL, Error>?
    private var resumed = false
    private var stderrTail = Data()

    func install(_ continuation: CheckedContinuation<URL, Error>) {
        lock.lock()
        self.continuation = continuation
        lock.unlock()
    }

    func consumeStdout(_ chunk: Data) {
        lock.lock()
        guard !resumed, let url = parser.consume(chunk) else {
            lock.unlock()
            return
        }
        resumed = true
        let continuation = self.continuation
        self.continuation = nil
        lock.unlock()
        continuation?.resume(returning: url)
    }

    func consumeStderr(_ chunk: Data) {
        lock.lock()
        stderrTail.append(chunk)
        if stderrTail.count > 4096 {
            stderrTail = stderrTail.suffix(4096)
        }
        lock.unlock()
    }

    /// Fails the start unless it already finished. Returns true when this call
    /// failed it.
    @discardableResult
    func fail(_ reason: String) -> Bool {
        lock.lock()
        guard !resumed else {
            lock.unlock()
            return false
        }
        resumed = true
        let continuation = self.continuation
        self.continuation = nil
        let detail = lastLine(of: stderrTail)
        lock.unlock()
        let message = detail.map { "\(reason): \($0)" } ?? reason
        continuation?.resume(throwing: SimpleError(message))
        return true
    }

    private func lastLine(of data: Data) -> String? {
        let lines = String(decoding: data, as: UTF8.self).split(whereSeparator: \.isNewline)
        return lines.last.map { displayLine(String($0)) }
    }
}
