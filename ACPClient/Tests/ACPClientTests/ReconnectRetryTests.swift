import Foundation
import XCTest
@testable import ACPClient
import ACPClientMocks

/// The retry loop with a fake clock (goals plan 23.5, part E, FR-92). Nothing here waits in real time.
@MainActor
final class ReconnectRetryTests: XCTestCase {
    private struct Refused: Error {}

    /// Fails the first `failures` connects (or with `error` when set), then connects through a healthy mock.
    private final class ScriptedConnection: WebSocketConnection, @unchecked Sendable {
        private let lock = NSLock()
        private var failuresLeft: Int
        private let error: Error?
        let healthy = MockWebSocketConnection()

        init(failures: Int, error: Error? = nil) {
            failuresLeft = failures
            self.error = error
        }

        func connect(headers: [String: String]) async throws {
            let failure: Error? = lock.withLock {
                guard failuresLeft > 0 else { return nil }
                failuresLeft -= 1
                return error ?? Refused()
            }
            if let failure { throw failure }
            try await healthy.connect(headers: headers)
        }

        func send(text: String) async throws { try await healthy.send(text: text) }
        func receive() async throws -> WebSocketEvent { try await healthy.receive() }
        func close() async { await healthy.close() }
        func ping() async throws { try await healthy.ping() }
    }

    private struct ScriptedProvider: WebSocketProviding {
        let connection: ScriptedConnection
        func makeConnection(url: URL) -> WebSocketConnection { connection }
    }

    /// Records each wait. `immediate` returns at once; otherwise a wait ends only when `fire()` is called.
    private final class RetryClock: @unchecked Sendable {
        private let lock = NSLock()
        private let immediate: Bool
        private var waiters: [CheckedContinuation<Void, Never>] = []
        private(set) var delays: [TimeInterval] = []

        init(immediate: Bool) { self.immediate = immediate }

        var count: Int { lock.withLock { delays.count } }

        func sleep(_ seconds: TimeInterval) async {
            if immediate {
                lock.withLock { delays.append(seconds) }
                return
            }
            await withCheckedContinuation { continuation in
                lock.withLock {
                    delays.append(seconds)
                    waiters.append(continuation)
                }
            }
        }

        func fire() {
            let pending = lock.withLock { () -> [CheckedContinuation<Void, Never>] in
                let current = waiters
                waiters = []
                return current
            }
            pending.forEach { $0.resume() }
        }
    }

    private final class Counter: @unchecked Sendable {
        private let lock = NSLock()
        private var value = 0
        var count: Int { lock.withLock { value } }
        func increment() { lock.withLock { value += 1 } }
    }

    private func makeManager(
        connection: ScriptedConnection,
        clock: RetryClock,
        services: Counter,
        maxAttempts: Int = ACPClientManager.keepTryingReconnects
    ) -> ACPClientManager {
        let suiteName = "ReconnectRetryTests-\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        let factory: (ACPClientConfiguration, JSONEncoder) -> ACPService = { config, encoder in
            services.increment()
            let client = ACPClient(
                configuration: config,
                socketProvider: ScriptedProvider(connection: connection),
                logger: NoOpLogger(),
                encoder: encoder
            )
            return ACPService(client: client)
        }
        let manager = ACPClientManager(
            defaults: defaults,
            shouldStartNetworkMonitoring: false,
            serviceFactory: factory,
            maxReconnectAttempts: maxAttempts
        )
        manager.reconnectSleep = { seconds in await clock.sleep(seconds) }
        manager.reconnectJitter = { 0.5 }
        return manager
    }

    private func config() -> ACPConnectionConfig {
        ACPConnectionConfig(endpoint: URL(string: "ws://localhost:8765")!)
    }

    private func waitUntil(_ condition: () -> Bool) async -> Bool {
        for _ in 0..<300 {
            if condition() { return true }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        return condition()
    }

    private func settle() async {
        try? await Task.sleep(nanoseconds: 100_000_000)
    }

    override func tearDown() {
        ACPClientManager.isAppActive = true
        super.tearDown()
    }

    func testTenFailuresThenSuccessKeepsTryingWithWaitsCappedAt30Seconds() async {
        let connection = ScriptedConnection(failures: 10)
        let clock = RetryClock(immediate: true)
        let services = Counter()
        let manager = makeManager(connection: connection, clock: clock, services: services)

        manager.connect(config: config())

        let connected = await waitUntil { manager.connectionState == .connected }
        XCTAssertTrue(connected, "the eleventh attempt succeeds")
        XCTAssertEqual(services.count, 11)
        XCTAssertEqual(clock.delays.count, 10)
        let expected: [TimeInterval] = [1, 2, 4, 8, 16, 30, 30, 30, 30, 30]
        XCTAssertEqual(clock.delays.count, expected.count)
        for (actual, want) in zip(clock.delays, expected) {
            XCTAssertEqual(actual, want, accuracy: 0.0001)
        }
    }

    func testARefusedCredentialStopsRetrying() async {
        let connection = ScriptedConnection(failures: 100, error: NativeWebSocketConnection.NativeWebSocketError.invalidStatusCode(401))
        let clock = RetryClock(immediate: true)
        let services = Counter()
        let manager = makeManager(connection: connection, clock: clock, services: services)

        manager.connect(config: config())
        _ = await waitUntil { if case .failed = manager.connectionState { return true } else { return false } }
        await settle()

        XCTAssertEqual(services.count, 1, "no second attempt after a 401")
        XCTAssertTrue(clock.delays.isEmpty)
    }

    func testBackgroundStopsRetryingAndForegroundResumes() async {
        let connection = ScriptedConnection(failures: 1)
        let clock = RetryClock(immediate: true)
        let services = Counter()
        let manager = makeManager(connection: connection, clock: clock, services: services)
        ACPClientManager.isAppActive = false

        manager.connect(config: config())
        _ = await waitUntil { if case .failed = manager.connectionState { return true } else { return false } }
        await settle()

        XCTAssertTrue(clock.delays.isEmpty, "no timer runs in the background")

        ACPClientManager.isAppActive = true
        manager.resumeConnectionIfNeeded()
        let connected = await waitUntil { manager.connectionState == .connected }
        XCTAssertTrue(connected, "coming back to the foreground connects at once")
    }

    func testOneRetryLoopAtATime() async {
        let connection = ScriptedConnection(failures: 100)
        let clock = RetryClock(immediate: false)
        let services = Counter()
        let manager = makeManager(connection: connection, clock: clock, services: services)

        manager.connect(config: config())
        let waiting = await waitUntil { clock.count == 1 }
        XCTAssertTrue(waiting)

        // Three more signals about the same failure while the wait is running: none starts a second loop.
        let current = try? XCTUnwrap(manager.service)
        if let current {
            manager.acpService(current, didChangeState: .failed(Refused()))
            manager.acpService(current, didChangeState: .disconnected)
            manager.acpService(current, didEncounterError: Refused())
        }
        await settle()
        XCTAssertEqual(clock.count, 1, "a running wait absorbs further failure signals")

        clock.fire()
        let second = await waitUntil { clock.count == 2 }
        XCTAssertTrue(second, "the next wait starts after the attempt fails")
        XCTAssertEqual(services.count, 2)
    }

    func testAHealthyConnectionIsNotReplacedByAStaleFailure() async {
        let connection = ScriptedConnection(failures: 0)
        let clock = RetryClock(immediate: true)
        let services = Counter()
        let manager = makeManager(connection: connection, clock: clock, services: services)

        manager.connect(config: config())
        let connected = await waitUntil { manager.connectionState == .connected }
        XCTAssertTrue(connected)

        if let current = manager.service {
            manager.acpService(current, didEncounterError: Refused())
        }
        await settle()

        XCTAssertEqual(services.count, 1, "a connected client keeps its service")
        XCTAssertTrue(clock.delays.isEmpty)
        XCTAssertEqual(manager.connectionState, .connected)
    }

    /// Connects after `delay`, or fails then when `error` is set.
    private final class SlowConnection: WebSocketConnection, @unchecked Sendable {
        private let delay: UInt64
        private let error: Error?
        let healthy = MockWebSocketConnection()

        init(milliseconds: UInt64, error: Error? = nil) {
            delay = milliseconds * 1_000_000
            self.error = error
        }

        func connect(headers: [String: String]) async throws {
            try? await Task.sleep(nanoseconds: delay)
            if let error { throw error }
            try await healthy.connect(headers: headers)
        }

        func send(text: String) async throws { try await healthy.send(text: text) }
        func receive() async throws -> WebSocketEvent { try await healthy.receive() }
        func close() async { await healthy.close() }
        func ping() async throws { try await healthy.ping() }
    }

    private struct AnyProvider: WebSocketProviding {
        let connection: WebSocketConnection
        func makeConnection(url: URL) -> WebSocketConnection { connection }
    }

    private func makeManager(connections: [WebSocketConnection], clock: RetryClock) -> ACPClientManager {
        var left = connections
        let manager = ACPClientManager(
            defaults: UserDefaults(suiteName: "ReconnectRetryTests-\(UUID().uuidString)")!,
            shouldStartNetworkMonitoring: false,
            serviceFactory: { config, encoder in
                let connection = left.count > 1 ? left.removeFirst() : left[0]
                return ACPService(client: ACPClient(
                    configuration: config,
                    socketProvider: AnyProvider(connection: connection),
                    logger: NoOpLogger(),
                    encoder: encoder
                ))
            },
            maxReconnectAttempts: ACPClientManager.keepTryingReconnects
        )
        manager.reconnectSleep = { seconds in await clock.sleep(seconds) }
        manager.reconnectJitter = { 0.5 }
        return manager
    }

    /// FR-92: a gateway that does not answer in time is tried again, as one that refuses the connection is.
    func testAnAttemptThatRunsPastItsDeadlineIsTriedAgain() async {
        let clock = RetryClock(immediate: true)
        let manager = makeManager(
            connections: [SlowConnection(milliseconds: 5_000), MockWebSocketConnection()],
            clock: clock
        )
        manager.connectDeadline = 0.1

        let first = await manager.connectAndWait(config: config())
        XCTAssertFalse(first)
        let connected = await waitUntil { manager.connectionState == .connected }
        XCTAssertTrue(connected, "the second attempt connects")
        XCTAssertEqual(clock.count, 1)
    }

    /// The first server refuses its credentials after the person has moved on to a second one.
    func testALateFailureOfTheEarlierServerDoesNotTouchTheNewConnection() async {
        let clock = RetryClock(immediate: false)
        let refused = NativeWebSocketConnection.NativeWebSocketError.invalidStatusCode(401)
        let manager = makeManager(
            connections: [SlowConnection(milliseconds: 150, error: refused), MockWebSocketConnection()],
            clock: clock
        )
        manager.connect(config: config())
        manager.connect(config: config())
        let connected = await waitUntil { manager.connectionState == .connected }
        XCTAssertTrue(connected)
        try? await Task.sleep(nanoseconds: 300_000_000)

        XCTAssertEqual(manager.connectionState, .connected, "the old failure must not show on the new connection")
        manager.acpService(manager.service!, didChangeState: .disconnected)
        let retrying = await waitUntil { clock.count == 1 }
        XCTAssertTrue(retrying, "reconnection is still on for the new server")
        manager.disconnect()
        clock.fire()
    }
}
