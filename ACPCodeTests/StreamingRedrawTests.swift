import XCTest
import Combine
import ACP
import ACPClient
@testable import ACPCode

// D-136: streamed agent output must not redraw the app shell. Chunks change the open chat and the Server Logs
// (through ServerLogStore), but not AppViewModel or ServerViewModel. A non-streaming notification still redraws.
// The harness is a copy of the one in WireLogCostTests.

@MainActor
final class StreamingRedrawTests: XCTestCase {
    private final class Connection: WebSocketConnection, @unchecked Sendable {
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

    private struct Provider: WebSocketProviding, @unchecked Sendable {
        let connection: Connection
        func makeConnection(url: URL) -> WebSocketConnection { connection }
    }

    private struct Harness {
        let model: AppViewModel
        let server: ServerViewModel
        let connection: Connection
        let responder: Task<Void, Never>
    }

    private func respond(_ id: Int, _ result: ACP.Value, on connection: Connection) {
        guard let data = try? JSONEncoder().encode(ACPWireMessage.response(.init(id: .int(id), result: result))) else { return }
        connection.enqueue(.text(String(decoding: data, as: UTF8.self)))
    }

    private func waitUntil(_ condition: () -> Bool) async -> Bool {
        for _ in 0..<500 where !condition() { try? await Task.sleep(nanoseconds: 10_000_000) }
        return condition()
    }

    /// A gateway server whose subscribe answers `headSeq`, with every request answered automatically.
    private func harness(headSeq: Int, gateway: Bool = true) async throws -> Harness {
        let connection = Connection()
        let client = ACPClient(configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil), socketProvider: Provider(connection: connection))
        let service = ACPService(client: client)
        let suite = "StreamingRedrawTests.\(UUID().uuidString)"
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
        let responder = Task { [self] in
            var answered = Set<Int>()
            while !Task.isCancelled {
                for request in connection.requests() {
                    guard let id = request["id"] as? Int, let method = request["method"] as? String, method != "initialize", !answered.contains(id) else { continue }
                    answered.insert(id)
                    switch method {
                    case "_acpcode/sessions/subscribe": respond(id, .object(["headSeq": .int(headSeq)]), on: connection)
                    case "_acpcode/sessions/read": respond(id, .object(["lastSeenSeq": .int(0)]), on: connection)
                    default: respond(id, .object([:]), on: connection)
                    }
                }
                try? await Task.sleep(nanoseconds: 5_000_000)
            }
        }
        server.updateAgentInfo(AgentProfile(id: nil, name: "bob", title: "Bob", version: "2.0.9", description: nil, modes: [],
                                            capabilities: AgentCapabilityState(loadSession: true), verifications: []))
        if gateway {
            server.updateGatewayInfo(GatewayInfo(version: "0.3.0-dev", extensions: ["projects", "sessions", "approvals", "git"]))
        }
        return Harness(model: model, server: server, connection: connection, responder: responder)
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

    func testStreamedChunksDoNotRedrawTheAppShellOrTheServer() async throws {
        let h = try await harness(headSeq: 0)
        defer { h.responder.cancel() }
        h.server.openSession("sess-1")
        let subscribed = await waitUntil { h.connection.requests().contains { $0["method"] as? String == "_acpcode/sessions/subscribe" } }
        XCTAssertTrue(subscribed)
        let replayed = await waitUntil { !h.server.isGatewayReplayPending(sessionId: "sess-1") }
        XCTAssertTrue(replayed)

        // The first live chunk bumps the session list once; it is not counted.
        h.connection.enqueue(eventNotification(1, text: "chunk-1 "))
        let first = await waitUntil { h.server.currentSessionViewModel?.chatMessages.last?.content.contains("chunk-1") == true }
        XCTAssertTrue(first)
        try? await Task.sleep(nanoseconds: 50_000_000)

        let session = try XCTUnwrap(h.server.currentSessionViewModel)
        var appPublishes = 0
        var serverPublishes = 0
        var sessionPublishes = 0
        let cancellables: [AnyCancellable] = [
            h.model.objectWillChange.sink { _ in appPublishes += 1 },
            h.server.objectWillChange.sink { _ in serverPublishes += 1 },
            session.objectWillChange.sink { _ in sessionPublishes += 1 },
        ]

        for seq in 2...21 { h.connection.enqueue(eventNotification(seq, text: "chunk-\(seq) ")) }
        let arrived = await waitUntil { session.chatMessages.last?.content.contains("chunk-21") == true }
        XCTAssertTrue(arrived)
        try? await Task.sleep(nanoseconds: 50_000_000) // drain the main queue

        XCTAssertEqual(appPublishes, 0, "streamed chunks must not redraw the app shell")
        XCTAssertEqual(serverPublishes, 0, "streamed chunks must not redraw the server view model")
        XCTAssertGreaterThan(sessionPublishes, 0, "the open chat still updates")
        XCTAssertFalse(h.model.serverLog.lines.isEmpty, "the Server Logs still receive lines")
        withExtendedLifetime(cancellables) {}
    }

    /// Without a gateway the chunks arrive as plain `session/update` notifications, which have their own log lines.
    func testPlainSessionUpdatesDoNotRedrawTheAppShellOrTheServer() async throws {
        let h = try await harness(headSeq: 0, gateway: false)
        defer { h.responder.cancel() }
        h.server.openSession("sess-1")
        try? await Task.sleep(nanoseconds: 200_000_000) // the session/load answer is in

        func chunk(_ text: String) -> WebSocketEvent {
            .text(#"{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"\#(text)"}}}}"#)
        }
        h.connection.enqueue(chunk("chunk-1 "))
        let first = await waitUntil { h.server.currentSessionViewModel?.chatMessages.last?.content.contains("chunk-1") == true }
        XCTAssertTrue(first)
        try? await Task.sleep(nanoseconds: 50_000_000)

        let session = try XCTUnwrap(h.server.currentSessionViewModel)
        var appPublishes = 0
        var serverPublishes = 0
        let cancellables: [AnyCancellable] = [
            h.model.objectWillChange.sink { _ in appPublishes += 1 },
            h.server.objectWillChange.sink { _ in serverPublishes += 1 },
        ]
        for index in 2...21 { h.connection.enqueue(chunk("chunk-\(index) ")) }
        let arrived = await waitUntil { session.chatMessages.last?.content.contains("chunk-21") == true }
        XCTAssertTrue(arrived)
        try? await Task.sleep(nanoseconds: 50_000_000)

        XCTAssertEqual(appPublishes, 0, "streamed chunks must not redraw the app shell")
        XCTAssertEqual(serverPublishes, 0, "streamed chunks must not redraw the server view model")
        withExtendedLifetime(cancellables) {}
    }

    func testANonStreamingNotificationStillRedrawsTheAppShell() async throws {
        let h = try await harness(headSeq: 0)
        defer { h.responder.cancel() }
        var appPublishes = 0
        let cancellable = h.model.objectWillChange.sink { _ in appPublishes += 1 }
        let notice = #"{"jsonrpc":"2.0","method":"_acpcode/notice","params":{"approvalId":"acpcode-perm-9","message":"answered elsewhere"}}"#
        h.connection.enqueue(.text(notice))
        let logged = await waitUntil { h.model.updates.contains { $0.message.hasPrefix("Notification _acpcode/notice") } }
        XCTAssertTrue(logged)
        try? await Task.sleep(nanoseconds: 50_000_000)
        XCTAssertGreaterThan(appPublishes, 0, "a notice is not streamed output and still redraws the app shell")
        withExtendedLifetime(cancellable) {}
    }
}

final class StreamingTrafficTests: XCTestCase {
    private func wire(_ json: String) throws -> ACPWireMessage {
        try JSONDecoder().decode(ACPWireMessage.self, from: Data(json.utf8))
    }

    func testAnAcpSessionUpdateIsStreamingContent() throws {
        let message = try wire(#"{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk"}}}"#)
        XCTAssertTrue(StreamingTraffic.isStreamingContent(message))
    }

    func testAGatewayEventWrappingASessionUpdateIsStreamingContent() throws {
        let message = try wire(#"{"jsonrpc":"2.0","method":"_acpcode/event","params":{"sessionId":"s","seq":4,"message":{"jsonrpc":"2.0","method":"session/update","params":{}}}}"#)
        XCTAssertTrue(StreamingTraffic.isStreamingContent(message))
    }

    func testAGatewayEventWrappingSomethingElseIsNotStreamingContent() throws {
        let message = try wire(#"{"jsonrpc":"2.0","method":"_acpcode/event","params":{"sessionId":"s","seq":5,"message":{"jsonrpc":"2.0","method":"_acpcode/turn_ended","params":{}}}}"#)
        XCTAssertFalse(StreamingTraffic.isStreamingContent(message))
    }

    func testAResponseIsNotStreamingContent() throws {
        let message = try wire(#"{"jsonrpc":"2.0","id":7,"result":{"sessionUpdate":"agent_message_chunk"}}"#)
        XCTAssertFalse(StreamingTraffic.isStreamingContent(message))
    }

    func testCodexDeltaNotificationsAreStreamingContent() throws {
        for method in ["item/agentMessage/delta", "item/commandExecution/outputDelta", "codex/event/plan_delta"] {
            let message = try wire(#"{"jsonrpc":"2.0","method":"\#(method)","params":{}}"#)
            XCTAssertTrue(StreamingTraffic.isStreamingContent(message), method)
        }
    }

    func testCodexTurnCompletedIsNotStreamingContent() throws {
        XCTAssertFalse(StreamingTraffic.isStreamingContent(try wire(#"{"jsonrpc":"2.0","method":"turn/completed","params":{}}"#)))
    }

    /// Through the app model, the way a Codex message really arrives.
    @MainActor
    func testCodexDeltasDoNotRedrawTheAppShell() throws {
        let suite = "StreamingTrafficTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        let model = AppViewModel(storage: .inMemory(), defaults: defaults, connectionManager: manager, shouldStartNetworkMonitoring: false, shouldConnectOnStartup: false)
        model.addServer(name: "Codex", scheme: "ws", host: "localhost:2347", token: "", cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "/tmp", serverType: .codexAppServer)
        let delta = try wire(#"{"jsonrpc":"2.0","method":"item/agentMessage/delta","params":{"threadId":"t","delta":"x"}}"#)
        let completed = try wire(#"{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"t"}}"#)
        var appPublishes = 0
        let cancellable = model.objectWillChange.sink { _ in appPublishes += 1 }
        let linesBefore = model.serverLog.lines.count

        for _ in 0..<10 { model.clientManager(manager, didReceiveMessage: delta) }
        XCTAssertEqual(appPublishes, 0, "Codex deltas must not redraw the app shell")
        XCTAssertGreaterThanOrEqual(model.serverLog.lines.count - linesBefore, 10, "the Server Logs still receive them")

        model.clientManager(manager, didReceiveMessage: completed)
        XCTAssertGreaterThan(appPublishes, 0, "the end of a turn still redraws")
        withExtendedLifetime(cancellable) {}
    }
}
