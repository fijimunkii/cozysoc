import CozySOCCore
import Foundation

struct ProcessResult: Sendable {
    var status: Int32
    var stdout: Data
    var stderr: Data
}

/// Runs a fixed system or bundled executable with fixed arguments: no shell,
/// no caller-supplied program, a minimal environment and a deadline.
enum ProcessRunner {
    static let maxOutputBytes = 256 * 1024

    static func run(_ executable: String, _ arguments: [String], timeout: Double) async throws -> ProcessResult {
        try await withCheckedThrowingContinuation { continuation in
            DispatchQueue.global(qos: .userInitiated).async {
                continuation.resume(with: Result { try runBlocking(executable, arguments, timeout: timeout) })
            }
        }
    }

    private static func runBlocking(_ executable: String, _ arguments: [String], timeout: Double) throws -> ProcessResult {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executable)
        process.arguments = arguments
        process.environment = ["PATH": "/usr/bin:/bin"]
        process.standardInput = FileHandle.nullDevice
        let stdoutPipe = Pipe()
        let stderrPipe = Pipe()
        process.standardOutput = stdoutPipe
        process.standardError = stderrPipe
        let box = ProcessBox(process)
        let finished = DispatchSemaphore(value: 0)
        process.terminationHandler = { _ in finished.signal() }
        try process.run()

        // Drain stderr on another thread so a full pipe cannot block the child.
        let stderrData = DataBox()
        let stderrDone = DispatchSemaphore(value: 0)
        DispatchQueue.global(qos: .utility).async {
            stderrData.set(stderrPipe.fileHandleForReading.readDataToEndOfFile())
            stderrDone.signal()
        }
        let timedOut = TimeoutFlag()
        let deadline = DispatchWorkItem {
            timedOut.set()
            box.process.terminate()
        }
        DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + timeout, execute: deadline)
        let stdoutData = stdoutPipe.fileHandleForReading.readDataToEndOfFile()
        finished.wait()
        deadline.cancel()
        stderrDone.wait()
        if timedOut.isSet {
            throw SimpleError("\((executable as NSString).lastPathComponent) did not finish within \(Int(timeout)) seconds")
        }
        return ProcessResult(
            status: process.terminationStatus,
            stdout: stdoutData.prefix(maxOutputBytes),
            stderr: stderrData.get().prefix(maxOutputBytes)
        )
    }
}

/// Process is not Sendable; it is touched from the deadline only to terminate.
final class ProcessBox: @unchecked Sendable {
    let process: Process
    init(_ process: Process) { self.process = process }
}

final class DataBox: @unchecked Sendable {
    private let lock = NSLock()
    private var data = Data()
    func set(_ value: Data) { lock.lock(); data = value; lock.unlock() }
    func get() -> Data { lock.lock(); defer { lock.unlock() }; return data }
}

final class TimeoutFlag: @unchecked Sendable {
    private let lock = NSLock()
    private var value = false
    func set() { lock.lock(); value = true; lock.unlock() }
    var isSet: Bool { lock.lock(); defer { lock.unlock() }; return value }
}
