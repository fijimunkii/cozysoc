import Foundation

/// Watches the output of one `cozysoc web --parent-pipe` child and hands each
/// requested one-time URL to the caller waiting for it.
///
/// The app asks for a URL in two ways: by starting the child, which prints its
/// first ready line, and by writing `new-bootstrap` to the child's standard
/// input, which makes it print another. `waitForURL` installs the waiter
/// before it runs the trigger, so a fast answer cannot be missed. A ready line
/// nobody asked for is ignored. Pipe handlers, the termination handler and the
/// deadline call in from other threads.
public final class WebOutputMonitor: @unchecked Sendable {
    public static let request = "new-bootstrap\n"

    private let lock = NSLock()
    private var parser = WebReadyURLParser()
    private var waiter: (id: Int, continuation: CheckedContinuation<URL, Error>)?
    private var nextID = 0
    private var exitReason: String?
    private var stderrTail = Data()

    public init() {}

    /// Waits for the next ready line. `trigger` starts the child or sends the
    /// request; if it throws, or nothing arrives within `timeout` seconds, or
    /// the child exits first, this throws. `onTimeout` runs only when the
    /// deadline is what ended the wait.
    public func waitForURL(timeout: Double, onTimeout: @escaping @Sendable () -> Void = {}, trigger: @Sendable () throws -> Void) async throws -> URL {
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<URL, Error>) in
            lock.lock()
            if let exitReason {
                lock.unlock()
                continuation.resume(throwing: SimpleError(exitReason))
                return
            }
            if let previous = waiter {
                waiter = nil
                lock.unlock()
                previous.continuation.resume(throwing: SimpleError("a newer request replaced this one"))
                lock.lock()
            }
            nextID += 1
            let id = nextID
            waiter = (id, continuation)
            lock.unlock()
            do {
                try trigger()
            } catch {
                fail(id: id, "cozysoc web could not be asked for an address: \(describe(error))")
                return
            }
            Task.detached { [self] in
                try? await Task.sleep(nanoseconds: UInt64(timeout * 1_000_000_000))
                if fail(id: id, "cozysoc web did not print an address within \(Self.seconds(timeout))") {
                    onTimeout()
                }
            }
        }
    }

    public func consumeStdout(_ chunk: Data) {
        lock.lock()
        let url = parser.consume(chunk)
        guard let url, let current = waiter else {
            lock.unlock()
            return
        }
        waiter = nil
        lock.unlock()
        current.continuation.resume(returning: url)
    }

    public func consumeStderr(_ chunk: Data) {
        lock.lock()
        stderrTail.append(chunk)
        if stderrTail.count > 4096 {
            stderrTail = Data(stderrTail.suffix(4096))
        }
        lock.unlock()
    }

    /// The child exited: fail any wait now and every later one.
    public func processExited(status: Int32) {
        lock.lock()
        var reason = "cozysoc web exited with status \(status)"
        if let detail = lastLine(of: stderrTail) {
            reason += ": \(detail)"
        }
        exitReason = reason
        let current = waiter
        waiter = nil
        lock.unlock()
        current?.continuation.resume(throwing: SimpleError(reason))
    }

    public var hasExited: Bool {
        lock.lock()
        defer { lock.unlock() }
        return exitReason != nil
    }

    /// Fails the wait with this id, if it is still pending. Returns true when
    /// this call failed it.
    @discardableResult
    private func fail(id: Int, _ reason: String) -> Bool {
        lock.lock()
        guard let current = waiter, current.id == id else {
            lock.unlock()
            return false
        }
        waiter = nil
        let detail = lastLine(of: stderrTail)
        lock.unlock()
        current.continuation.resume(throwing: SimpleError(detail.map { "\(reason): \($0)" } ?? reason))
        return true
    }

    private func lastLine(of data: Data) -> String? {
        String(decoding: data, as: UTF8.self).split(whereSeparator: \.isNewline).last.map { displayLine(String($0)) }
    }

    private static func seconds(_ value: Double) -> String {
        value >= 1 ? "\(Int(value)) seconds" : "\(value) seconds"
    }
}
