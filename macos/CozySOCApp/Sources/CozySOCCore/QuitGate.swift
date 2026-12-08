import Foundation

/// What the app is doing to the background service.
public enum ServiceOperation: Sendable, Equatable {
    case turningOn
    case turningOff
    case uninstalling
    case repairing

    public var menuLabel: String {
        switch self {
        case .turningOn: "Turning on…"
        case .turningOff: "Turning off…"
        case .uninstalling: "Uninstalling…"
        case .repairing: "Repairing…"
        }
    }
}

/// Decides when the app may quit, including at logout, restart and shutdown.
///
/// - Idle, or only waiting for the person to answer a question with nothing
///   started: quit now and abandon the operation.
/// - A service step running: defer (`terminateLater`) until it finishes, so it
///   is not cut off between, say, stopping a developer service and removing
///   its plist.
/// - The step is still running `stepBound` seconds after the quit request:
///   quit anyway, so a logout is never held up indefinitely. Every state a
///   step can be cut off in is recoverable (see docs/development/macos-app.md).
public struct QuitGate: Sendable, Equatable {
    public enum Phase: Sendable, Equatable {
        case idle
        /// A question is on screen; nothing has changed since it was asked.
        case waitingForPerson(ServiceOperation)
        case running(ServiceOperation)
    }

    public enum Reply: Sendable, Equatable {
        case now
        /// Answer later; the id ties the bound timer to this request.
        case later(id: Int)
    }

    /// The 30-second launchd stop poll, plus a margin for the calls around
    /// it. Turn On's retry of a refused registration after replacing a
    /// developer service can run longer; a quit cuts it off with nothing
    /// registered and the data kept, which Turn On recovers. Repair… can run
    /// longer too; a quit cuts it off with the service still registered, or,
    /// between turning it off and registering it again, with nothing
    /// registered and the data kept, which Turn On recovers.
    public static let stepBound: Double = 35

    public private(set) var phase: Phase = .idle
    /// A quit was deferred and has not been answered yet.
    public private(set) var terminationPending = false
    private var requestID = 0

    public init() {}

    public var operation: ServiceOperation? {
        switch phase {
        case .idle: nil
        case .waitingForPerson(let operation), .running(let operation): operation
        }
    }

    public mutating func begin(_ operation: ServiceOperation) {
        phase = .running(operation)
    }

    /// Called before a question. Returns false when a quit is already waiting
    /// for this step, in which case the question is not asked and the step
    /// should treat it as declined.
    public mutating func askPerson() -> Bool {
        guard !terminationPending else {
            return false
        }
        if case .running(let operation) = phase {
            phase = .waitingForPerson(operation)
        }
        return true
    }

    public mutating func personAnswered() {
        if case .waitingForPerson(let operation) = phase {
            phase = .running(operation)
        }
    }

    public mutating func requestTermination() -> Reply {
        guard case .running = phase else {
            return .now
        }
        if !terminationPending {
            requestID += 1
            terminationPending = true
        }
        return .later(id: requestID)
    }

    /// The step finished. Returns true when a deferred quit must now be
    /// answered; the app then quits without showing the step's result.
    public mutating func finish() -> Bool {
        phase = .idle
        defer { terminationPending = false }
        return terminationPending
    }

    /// `stepBound` passed since the quit request. Returns true when the quit
    /// is still waiting and must be answered now.
    public mutating func boundElapsed(id: Int) -> Bool {
        guard terminationPending, id == requestID else {
            return false
        }
        terminationPending = false
        return true
    }
}
