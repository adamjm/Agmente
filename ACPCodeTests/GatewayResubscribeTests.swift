import XCTest
import ACP
import ACPClient
@testable import ACPCode

// A gap in `seq` resubscribes from the last event applied, but only one subscribe per session is in flight
// at a time. Without that, every event after a gap sends the same subscribe again (the endless loop of the
// closed elicitation hole). The harness is a copy of the one in WireLogCostTests, with no automatic responder:
// each subscribe is answered by hand.

@MainActor
final class GatewayResubscribeTests: XCTestCase {
    private final class ResubConnection: WebSocketConnection, @unchecked Sendable {
        private let lock = NSLock()
        private var events: [WebSocketEvent] = []
        private var texts: [String] = []
        func connect(headers: [String: String]) async throws {}
        func send(text: String) async throws { lock.lock(); texts.append(text); lock.unlock() }
        func receive() async throws -> WebSocketEvent {
            while true {
                lock.lock()
                if !events.isEmpty { let e = events.removeFirst(); lock.unlock(); return e }
                lock.unlock()
                try await Task.sleep(nanoseconds: 1_000_000)
            }
        }
        func close() async {}
        func ping() async throws {}
        func enqueue(_ event: WebSocketEvent) { lock.lock(); events.append(event); lock.unlock() }
        func requests() -> [[String: Any]] {
            lock.lock(); defer { lock.unlock() }
            return texts.compactMap { try? JSONSerialization.jsonObject(with: Data($0.utf8)) as? [String: Any] }
        }
    }

    private struct ResubProvider: WebSocketProviding, @unchecked Sendable {
        let connection: ResubConnection
        func makeConnection(url: URL) -> WebSocketConnection { connection }
    }

    private struct ResubHarness {
        let model: AppViewModel
        let server: ServerViewModel
        let connection: ResubConnection
    }

    private func respond(_ id: Int, _ result: ACP.Value, on connection: ResubConnection) {
        guard let data = try? JSONEncoder().encode(ACPWireMessage.response(.init(id: .int(id), result: result))) else { return }
        connection.enqueue(.text(String(decoding: data, as: UTF8.self)))
    }

    private func waitUntil(_ condition: () -> Bool) async -> Bool {
        for _ in 0..<500 where !condition() { try? await Task.sleep(nanoseconds: 10_000_000) }
        return condition()
    }

    /// Connects a gateway server. Only `initialize` is answered; subscribes are answered by the test.
    private func makeHarness(gateway: Bool = true) async throws -> ResubHarness {
        let connection = ResubConnection()
        let client = ACPClient(configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil), socketProvider: ResubProvider(connection: connection))
        let service = ACPService(client: client)
        let suite = "GatewayResubscribeTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false, serviceFactory: { _, _ in service })
        let model = AppViewModel(storage: .inMemory(), defaults: defaults, connectionManager: manager, shouldStartNetworkMonitoring: false, shouldConnectOnStartup: false)
        model.addServer(name: "Gateway", scheme: "ws", host: "localhost:1234", token: "", cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "/tmp")
        let server = try XCTUnwrap(model.selectedServerViewModel)
        Task {
            for _ in 0..<500 {
                if let request = connection.requests().first(where: { $0["method"] as? String == "initialize" }), let id = request["id"] as? Int {
                    respond(id, .object(["protocolVersion": .number(1), "agentCapabilities": .object(["loadSession": .bool(true)])]), on: connection)
                    return
                }
                try? await Task.sleep(nanoseconds: 5_000_000)
            }
        }
        let connected = await waitUntil { manager.connectionState == .connected }
        XCTAssertTrue(connected)
        let initialized = await waitUntil { manager.isInitialized }
        XCTAssertTrue(initialized)
        server.updateAgentInfo(AgentProfile(id: nil, name: "bob", title: "Bob", version: "2.0.9", description: nil, modes: [],
                                            capabilities: AgentCapabilityState(loadSession: true), verifications: []))
        if gateway {
            server.updateGatewayInfo(GatewayInfo(version: "0.3.0-dev", extensions: ["projects", "sessions", "approvals", "git"]))
        }
        return ResubHarness(model: model, server: server, connection: connection)
    }

    /// The ids of the `_acpcode/sessions/subscribe` requests sent so far, oldest first.
    private func subscribeIds(_ connection: ResubConnection) -> [Int] {
        connection.requests().compactMap { request in
            guard request["method"] as? String == "_acpcode/sessions/subscribe" else { return nil }
            return request["id"] as? Int
        }
    }

    private func eventNotification(_ seq: Int, text: String) -> WebSocketEvent {
        let update: [String: Any] = ["sessionId": "sess-1", "update": ["sessionUpdate": "agent_message_chunk", "content": ["type": "text", "text": text]]]
        let params: [String: Any] = [
            "sessionId": "sess-1", "seq": seq,
            "message": ["jsonrpc": "2.0", "method": "session/update", "params": update],
        ]
        let data = try! JSONSerialization.data(withJSONObject: ["jsonrpc": "2.0", "method": GatewayEvent.method, "params": params])
        return .text(String(decoding: data, as: UTF8.self))
    }

    /// Not a gap case; it shares this file's harness. A direct `session/load` replays history as separate updates,
    /// so the chat list must not hold the first row that arrives.
    func testDirectLoadFollowsNewestRowsUntilThePrompt() async throws {
        let h = try await makeHarness(gateway: false)
        h.server.selectedSessionId = "sess-1"
        h.server.sendLoadSession("sess-1")

        let session = try XCTUnwrap(h.server.currentSessionViewModel)
        XCTAssertTrue(session.followsNewestRows)
        session.addUserMessage(content: "next prompt", images: [])
        XCTAssertFalse(session.followsNewestRows)
    }

    func testRepeatedGapsCauseOneSubscribe() async throws {
        let h = try await makeHarness()
        h.server.openSession("sess-1")
        let first = await waitUntil { self.subscribeIds(h.connection).count == 1 }
        XCTAssertTrue(first, "the first open subscribes")
        respond(try XCTUnwrap(subscribeIds(h.connection).first), .object(["headSeq": .int(0)]), on: h.connection)
        _ = await waitUntil { !h.server.isGatewayReplayPending(sessionId: "sess-1") }
        try? await Task.sleep(nanoseconds: 100_000_000) // the in-flight mark clears when the request task ends

        h.connection.enqueue(eventNotification(1, text: "one"))
        _ = await waitUntil { h.model.updates.contains { $0.message.contains("one") } }

        // The gateway's answers to the gap subscribe never come. Events 3, 4 and 5 each show a gap.
        h.connection.enqueue(eventNotification(3, text: "three"))
        let gapSent = await waitUntil { self.subscribeIds(h.connection).count == 2 }
        XCTAssertTrue(gapSent, "the first gap resubscribes")
        h.connection.enqueue(eventNotification(4, text: "four"))
        h.connection.enqueue(eventNotification(5, text: "five"))
        try? await Task.sleep(nanoseconds: 300_000_000)

        XCTAssertEqual(subscribeIds(h.connection).count, 2, "the original subscribe and one for the gap, no more")
    }

    func testAfterTheGapSubscribeIsAnsweredANewGapSubscribesAgain() async throws {
        let h = try await makeHarness()
        h.server.openSession("sess-1")
        _ = await waitUntil { self.subscribeIds(h.connection).count == 1 }
        respond(try XCTUnwrap(subscribeIds(h.connection).first), .object(["headSeq": .int(0)]), on: h.connection)
        _ = await waitUntil { !h.server.isGatewayReplayPending(sessionId: "sess-1") }
        try? await Task.sleep(nanoseconds: 100_000_000) // the in-flight mark clears when the request task ends

        h.connection.enqueue(eventNotification(1, text: "one"))
        _ = await waitUntil { h.model.updates.contains { $0.message.contains("one") } }
        h.connection.enqueue(eventNotification(3, text: "three"))
        _ = await waitUntil { self.subscribeIds(h.connection).count == 2 }

        // Answer the gap subscribe with nothing to replay: the app is at seq 1 and the gateway's head is 1.
        respond(try XCTUnwrap(subscribeIds(h.connection).last), .object(["headSeq": .int(1)]), on: h.connection)
        _ = await waitUntil { !h.server.isGatewayReplayPending(sessionId: "sess-1") }
        try? await Task.sleep(nanoseconds: 100_000_000) // the in-flight mark clears when the request task ends

        h.connection.enqueue(eventNotification(5, text: "five"))
        let againSent = await waitUntil { self.subscribeIds(h.connection).count == 3 }
        XCTAssertTrue(againSent, "a gap after the answer subscribes again")
    }
}
