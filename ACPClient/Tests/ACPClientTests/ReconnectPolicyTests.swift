import XCTest
import ACPCodeTransport
@testable import ACPClient

/// The reconnection rules (goals plan 23.5, part E).
final class ReconnectPolicyTests: XCTestCase {
    func testTheWaitDoublesAndStopsAtThirtySeconds() {
        XCTAssertEqual(ReconnectPolicy.delay(attempt: 1, base: 1, jitter: 0.5), 1.0, accuracy: 0.0001)
        XCTAssertEqual(ReconnectPolicy.delay(attempt: 2, base: 1, jitter: 0.5), 2.0, accuracy: 0.0001)
        XCTAssertEqual(ReconnectPolicy.delay(attempt: 3, base: 1, jitter: 0.5), 4.0, accuracy: 0.0001)
        XCTAssertEqual(ReconnectPolicy.delay(attempt: 6, base: 1, jitter: 0.5), 30.0, accuracy: 0.0001)
        XCTAssertEqual(ReconnectPolicy.delay(attempt: 40, base: 1, jitter: 0.5), 30.0, accuracy: 0.0001)
    }

    func testJitterSpreadsTheWaitByTwentyPercentAndNeverPassesTheCap() {
        XCTAssertEqual(ReconnectPolicy.delay(attempt: 3, base: 1, jitter: 0), 3.2, accuracy: 0.0001)
        XCTAssertEqual(ReconnectPolicy.delay(attempt: 3, base: 1, jitter: 1), 4.8, accuracy: 0.0001)
        XCTAssertEqual(ReconnectPolicy.delay(attempt: 6, base: 1, jitter: 1), 30.0, accuracy: 0.0001)
        // A jitter outside 0...1 is clamped, so it cannot make the wait negative or unbounded.
        XCTAssertEqual(ReconnectPolicy.delay(attempt: 3, base: 1, jitter: -4), 3.2, accuracy: 0.0001)
    }

    func testARefusedCredentialStopsRetrying() {
        XCTAssertTrue(ReconnectPolicy.stopsRetrying(NativeWebSocketConnection.NativeWebSocketError.invalidStatusCode(401)))
        XCTAssertTrue(ReconnectPolicy.stopsRetrying(NativeWebSocketConnection.NativeWebSocketError.invalidStatusCode(403)))
    }

    func testOtherFailuresKeepRetrying() {
        XCTAssertFalse(ReconnectPolicy.stopsRetrying(NativeWebSocketConnection.NativeWebSocketError.invalidStatusCode(502)))
        XCTAssertFalse(ReconnectPolicy.stopsRetrying(NativeWebSocketConnection.NativeWebSocketError.disconnected))
        XCTAssertFalse(ReconnectPolicy.stopsRetrying(nil))
    }

    func testAConnectionCountsAsStableOnlyAfterTenSeconds() {
        XCTAssertFalse(ReconnectPolicy.isStable(connectedFor: 9.9))
        XCTAssertTrue(ReconnectPolicy.isStable(connectedFor: 10))
    }
}

/// Records the handler the manager gives it, so a test can say when the network changes.
private final class FakePathMonitor: NetworkPathMonitoring {
    private(set) var started = false
    private(set) var cancelled = false
    private var onChange: (@Sendable (Bool) -> Void)?

    func start(onChange: @escaping @Sendable (Bool) -> Void) {
        started = true
        self.onChange = onChange
    }

    func cancel() {
        cancelled = true
    }

    func report(available: Bool) {
        onChange?(available)
    }
}

@MainActor
final class ReconnectNetworkPathTests: XCTestCase {
    func testThePathMonitorDrivesTheNetworkFlag() async throws {
        let monitor = FakePathMonitor()
        let suite = "test-\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { UserDefaults.standard.removePersistentDomain(forName: suite) }

        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: true, pathMonitor: monitor)
        XCTAssertTrue(monitor.started)

        monitor.report(available: false)
        try await Task.sleep(nanoseconds: 50_000_000)
        XCTAssertFalse(manager.isNetworkAvailable)

        monitor.report(available: true)
        try await Task.sleep(nanoseconds: 50_000_000)
        XCTAssertTrue(manager.isNetworkAvailable)
    }
}
