import Foundation
import ACPClient

public final class MockWebSocketConnection: WebSocketConnection, @unchecked Sendable {
    public enum MockError: Error { case noEvent }

    private struct State {
        var isConnected = false
        var sentTexts: [String] = []
        var pingCount = 0
        var receivedHeaders: [String: String] = [:]
        var events: [WebSocketEvent] = []
    }

    // The test and the client's receive loop use the mock from different threads, so every access is locked.
    private let lock = NSLock()
    private var state = State()

    public var isConnected: Bool { lock.withLock { state.isConnected } }
    public var sentTexts: [String] { lock.withLock { state.sentTexts } }
    public var pingCount: Int { lock.withLock { state.pingCount } }
    public var receivedHeaders: [String: String] { lock.withLock { state.receivedHeaders } }

    public init() {}

    public func connect(headers: [String : String]) async throws {
        lock.withLock {
            state.receivedHeaders = headers
            state.isConnected = true
        }
    }

    public func send(text: String) async throws {
        lock.withLock { state.sentTexts.append(text) }
    }

    public func receive() async throws -> WebSocketEvent {
        while true {
            if let event = lock.withLock({ state.events.isEmpty ? nil : state.events.removeFirst() }) { return event }
            try await Task.sleep(nanoseconds: 1_000_00)
        }
    }

    public func close() async {
        lock.withLock { state.isConnected = false }
    }

    public func ping() async throws {
        lock.withLock { state.pingCount += 1 }
    }

    public func enqueue(_ event: WebSocketEvent) {
        lock.withLock { state.events.append(event) }
    }
}

public struct MockWebSocketProvider: WebSocketProviding {
    public let connection: MockWebSocketConnection

    public init(connection: MockWebSocketConnection = MockWebSocketConnection()) {
        self.connection = connection
    }

    public func makeConnection(url: URL) -> WebSocketConnection {
        connection
    }
}

public final class CapturingDelegate: ACPClientDelegate {
    // Callbacks arrive on the client's thread while the test reads.
    private let lock = NSLock()
    private var _states: [ACPConnectionState] = []
    public var states: [ACPConnectionState] { lock.withLock { _states } }
    private var _messages: [ACPWireMessage] = []
    public var messages: [ACPWireMessage] { lock.withLock { _messages } }
    private var _errors: [Error] = []
    public var errors: [Error] { lock.withLock { _errors } }

    public init() {}

    public func acpClient(_ client: ACPClient, didChangeState state: ACPConnectionState) {
        lock.withLock { _states.append(state) }
    }

    public func acpClient(_ client: ACPClient, didReceiveMessage message: ACPWireMessage) {
        lock.withLock { _messages.append(message) }
    }

    public func acpClient(_ client: ACPClient, didEncounterError error: any Error) {
        lock.withLock { _errors.append(error) }
    }
}