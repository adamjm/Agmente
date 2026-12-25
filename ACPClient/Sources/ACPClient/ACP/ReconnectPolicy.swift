import Foundation
import Network
import ACPCodeTransport

// The rules of automatic reconnection (goals plan 23.5, part E). Pure, so each rule is tested without a socket.

public enum ReconnectPolicy {
    /// The longest wait between two attempts.
    public static let maxDelay: TimeInterval = 30
    /// A connection that stays up this long counts as stable. Only then does the wait start again from the beginning,
    /// so a connection that drops at once cannot make a busy loop.
    public static let stableAfter: TimeInterval = 10

    /// The wait before attempt `attempt` (1 for the first). It doubles from `base` and stops at `maxDelay`. `jitter` is
    /// a number from 0 to 1 that spreads the wait by up to 20 percent either way, so many clients do not retry together.
    public static func delay(attempt: Int, base: TimeInterval, jitter: Double) -> TimeInterval {
        let exponent = Double(max(attempt, 1) - 1)
        let grown = min(base * pow(2, min(exponent, 30)), maxDelay)
        let spread = 0.8 + 0.4 * min(max(jitter, 0), 1)
        return min(grown * spread, maxDelay)
    }

    /// True when a failure means the gateway refused the credentials (HTTP 401 or 403 at the handshake). Retrying
    /// cannot help, so automatic reconnection stops.
    public static func stopsRetrying(_ error: Error?) -> Bool {
        guard let error = error as? NativeWebSocketConnection.NativeWebSocketError,
              case .invalidStatusCode(let code) = error else { return false }
        return code == 401 || code == 403
    }

    /// True when a connection that lasted `connectedFor` seconds counts as stable.
    public static func isStable(connectedFor: TimeInterval) -> Bool {
        connectedFor >= stableAfter
    }
}

/// Reports whether the device has a usable network path. The system monitor is one conformer; tests pass their own.
public protocol NetworkPathMonitoring: AnyObject {
    /// Starts reporting. `onChange` receives true when the path is satisfied, and false when it is not.
    func start(onChange: @escaping @Sendable (Bool) -> Void)
    func cancel()
}

public final class SystemNetworkPathMonitor: NetworkPathMonitoring {
    private let monitor = NWPathMonitor()
    private let queue = DispatchQueue(label: "ACPClientManager.NetworkMonitor")

    public init() {}

    deinit {
        monitor.cancel()
    }

    public func start(onChange: @escaping @Sendable (Bool) -> Void) {
        monitor.pathUpdateHandler = { path in
            onChange(path.status == .satisfied)
        }
        monitor.start(queue: queue)
    }

    public func cancel() {
        monitor.cancel()
    }
}
