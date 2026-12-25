import XCTest
import ACP
import ACPClient
@testable import ACPCode

// The tail open (goals plan 23.5, part D, FR-91): a cold open loads the last turns, applies the session state
// the gateway sends first, keeps turn numbers right, continues without a duplicate or a gap, and reconnects from
// the last event without loading the tail again. The harness is a copy of the one in GatewayResubscribeTests,
// with the `tail` extension listed and every subscribe answered by the test.

@MainActor
final class GatewayTailReplayTests: XCTestCase {
    private final class TailConnection: WebSocketConnection, @unchecked Sendable {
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

    private struct TailProvider: WebSocketProviding, @unchecked Sendable {
        let connection: TailConnection
        func makeConnection(url: URL) -> WebSocketConnection { connection }
    }

    private struct TailHarness {
        let model: AppViewModel
        let server: ServerViewModel
        let connection: TailConnection
    }

    private func respond(_ id: Int, _ result: ACP.Value, on connection: TailConnection) {
        guard let data = try? JSONEncoder().encode(ACPWireMessage.response(.init(id: .int(id), result: result))) else { return }
        connection.enqueue(.text(String(decoding: data, as: UTF8.self)))
    }

    private func waitUntil(_ condition: () -> Bool) async -> Bool {
        for _ in 0..<500 where !condition() { try? await Task.sleep(nanoseconds: 10_000_000) }
        return condition()
    }

    private func makeHarness() async throws -> TailHarness {
        let connection = TailConnection()
        let client = ACPClient(configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil), socketProvider: TailProvider(connection: connection))
        let service = ACPService(client: client)
        let suite = "GatewayTailReplayTests.\(UUID().uuidString)"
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
        server.updateGatewayInfo(GatewayInfo(version: "0.3.0-dev", extensions: ["projects", "sessions", "approvals", "git", "tail"]))
        return TailHarness(model: model, server: server, connection: connection)
    }

    private func subscribeRequests(_ connection: TailConnection) -> [[String: Any]] {
        connection.requests().filter { $0["method"] as? String == "_acpcode/sessions/subscribe" }
    }

    private func subscribeParams(_ request: [String: Any]) -> [String: Any] {
        request["params"] as? [String: Any] ?? [:]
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

    /// A plan update, logged before the loaded turns: the state the gateway sends ahead of the tail.
    private func planState() -> ACP.Value {
        .object([
            "method": .string("session/update"),
            "params": .object([
                "sessionId": .string("sess-1"),
                "update": .object([
                    "sessionUpdate": .string("plan"),
                    "entries": .array([.object(["content": .string("Step A"), "status": .string("pending"), "priority": .string("medium")])]),
                ]),
            ]),
        ])
    }

    private func tailAnswer(headSeq: Int = 3, fromSeq: Int = 2, turnsBefore: Int = 4, state: [ACP.Value] = []) -> ACP.Value {
        .object([
            "headSeq": .int(headSeq),
            "fromSeq": .int(fromSeq),
            "turnsBefore": .int(turnsBefore),
            "state": .array(state),
        ])
    }

    /// Opens the session and answers the first subscribe with a tail that starts at `fromSeq`.
    private func openTail(_ h: TailHarness, fromSeq: Int = 2, turnsBefore: Int = 4) async throws {
        h.server.openSession("sess-1")
        let sent = await waitUntil { self.subscribeRequests(h.connection).count == 1 }
        XCTAssertTrue(sent)
        let request = try XCTUnwrap(subscribeRequests(h.connection).first)
        respond(try XCTUnwrap(request["id"] as? Int),
                tailAnswer(headSeq: 3, fromSeq: fromSeq, turnsBefore: turnsBefore, state: [planState()]),
                on: h.connection)
    }

    func testColdOpenAsksForTheTailAndAppliesTheStateBeforeTheReplay() async throws {
        let h = try await makeHarness()
        h.server.openSession("sess-1")
        let sent = await waitUntil { self.subscribeRequests(h.connection).count == 1 }
        XCTAssertTrue(sent)
        let request = try XCTUnwrap(subscribeRequests(h.connection).first)
        let params = subscribeParams(request)
        XCTAssertEqual(params["afterSeq"] as? Int, 0)
        XCTAssertEqual(params["tailTurns"] as? Int, 5, "a cold open loads the last 5 turns")

        respond(try XCTUnwrap(request["id"] as? Int), tailAnswer(state: [planState()]), on: h.connection)
        let applied = await waitUntil { h.server.currentSessionViewModel?.forkMeta.plan?.count == 1 }
        XCTAssertTrue(applied, "the state the gateway sent before the tail is applied")
        XCTAssertEqual(h.server.gatewayLastSeq(for: "sess-1"), 1, "events start at seq 2, so seq 1 counts as applied")
        XCTAssertTrue(h.server.gatewayHasEarlierHistory("sess-1"))
    }

    func testTurnNumbersCountFromTheFirstTurnOfTheLog() async throws {
        let h = try await makeHarness()
        try await openTail(h, fromSeq: 2, turnsBefore: 4)
        _ = await waitUntil { h.server.gatewayTurnOffset(for: "sess-1") == 4 }
        XCTAssertEqual(h.server.gatewayTurn(1, sessionId: "sess-1"), 5, "the first loaded turn is turn 5 for the gateway")
        XCTAssertEqual(h.server.gatewayTurn(2, sessionId: "sess-1"), 6)
    }

    func testReplayAfterTheTailHasNoDuplicateAndNoGap() async throws {
        let h = try await makeHarness()
        try await openTail(h, fromSeq: 2, turnsBefore: 4)
        _ = await waitUntil { h.server.gatewayLastSeq(for: "sess-1") == 1 }

        // The replay of the loaded part (2 and 3), then a live event (4), in order, as the gateway sends them.
        h.connection.enqueue(eventNotification(2, text: "two"))
        h.connection.enqueue(eventNotification(3, text: "three"))
        h.connection.enqueue(eventNotification(4, text: "four"))
        let applied = await waitUntil { h.server.gatewayLastSeq(for: "sess-1") == 4 }
        XCTAssertTrue(applied)
        // A repeat of an event already applied is dropped.
        h.connection.enqueue(eventNotification(3, text: "three"))
        try? await Task.sleep(nanoseconds: 200_000_000)

        let text = h.server.currentSessionViewModel?.chatMessages.map(\.content).joined(separator: " ") ?? ""
        XCTAssertEqual(text.components(separatedBy: "three").count - 1, 1, "a repeated event is not shown twice")
        XCTAssertEqual(text.components(separatedBy: "two").count - 1, 1)
        XCTAssertEqual(text.components(separatedBy: "four").count - 1, 1)
        XCTAssertEqual(subscribeRequests(h.connection).count, 1, "no gap, so no second subscribe")
    }

    func testReconnectContinuesFromTheLastEventAndDoesNotLoadTheTailAgain() async throws {
        let h = try await makeHarness()
        try await openTail(h, fromSeq: 2, turnsBefore: 4)
        _ = await waitUntil { h.server.gatewayLastSeq(for: "sess-1") == 1 }
        h.connection.enqueue(eventNotification(2, text: "two"))
        h.connection.enqueue(eventNotification(3, text: "three"))
        _ = await waitUntil { h.server.gatewayLastSeq(for: "sess-1") == 3 }

        // The socket drops and comes back: the gateway forgot the subscription.
        h.server.resubscribeGatewaySessionIfNeeded()
        let again = await waitUntil { self.subscribeRequests(h.connection).count == 2 }
        XCTAssertTrue(again)
        let request = try XCTUnwrap(subscribeRequests(h.connection).last)
        let params = subscribeParams(request)
        XCTAssertEqual(params["afterSeq"] as? Int, 3, "continues after the last event applied")
        XCTAssertNil(params["tailTurns"], "the tail is not asked for again")
        respond(try XCTUnwrap(request["id"] as? Int), .object(["headSeq": .int(3)]), on: h.connection)
        try? await Task.sleep(nanoseconds: 100_000_000)

        XCTAssertTrue(h.server.gatewayHasEarlierHistory("sess-1"), "the older turns are still not loaded")
        XCTAssertEqual(h.server.gatewayTurnOffset(for: "sess-1"), 4, "the turn offset is kept")
    }

    func testLoadEarlierGoesTwentyThenTheWholeLog() async throws {
        let h = try await makeHarness()
        try await openTail(h, fromSeq: 9, turnsBefore: 8)
        _ = await waitUntil { h.server.gatewayHasEarlierHistory("sess-1") }

        h.server.loadEarlierGatewayHistory("sess-1")
        let second = await waitUntil { self.subscribeRequests(h.connection).count == 2 }
        XCTAssertTrue(second)
        let twenty = subscribeParams(try XCTUnwrap(subscribeRequests(h.connection).last))
        XCTAssertEqual(twenty["afterSeq"] as? Int, 0)
        XCTAssertEqual(twenty["tailTurns"] as? Int, 20)
        respond(try XCTUnwrap(subscribeRequests(h.connection).last?["id"] as? Int),
                tailAnswer(headSeq: 3, fromSeq: 4, turnsBefore: 3), on: h.connection)
        _ = await waitUntil { h.server.gatewayTurnOffset(for: "sess-1") == 3 }
        XCTAssertTrue(h.server.gatewayHasEarlierHistory("sess-1"), "turns are still missing after 20")

        h.server.loadEarlierGatewayHistory("sess-1")
        let third = await waitUntil { self.subscribeRequests(h.connection).count == 3 }
        XCTAssertTrue(third)
        let whole = subscribeParams(try XCTUnwrap(subscribeRequests(h.connection).last))
        XCTAssertNil(whole["tailTurns"], "the whole log leaves tailTurns out")
        respond(try XCTUnwrap(subscribeRequests(h.connection).last?["id"] as? Int),
                .object(["headSeq": .int(3)]), on: h.connection)
        let cleared = await waitUntil { !h.server.gatewayHasEarlierHistory("sess-1") }
        XCTAssertTrue(cleared, "after the whole log nothing is left to load")
        XCTAssertEqual(h.server.gatewayTurnOffset(for: "sess-1"), 0, "the turn numbers are the gateway's again")
    }

    /// The gateway sends the replay right behind the answer, and an event can reach the app first.
    func testEventsThatArriveBeforeTheAnswerAreShown() async throws {
        let h = try await makeHarness()
        h.server.openSession("sess-1")
        let sent = await waitUntil { self.subscribeRequests(h.connection).count == 1 }
        XCTAssertTrue(sent)
        h.connection.enqueue(eventNotification(2, text: "two"))
        h.connection.enqueue(eventNotification(3, text: "three"))
        try? await Task.sleep(nanoseconds: 100_000_000)
        respond(try XCTUnwrap(subscribeRequests(h.connection).first?["id"] as? Int), tailAnswer(), on: h.connection)
        h.connection.enqueue(eventNotification(4, text: "four"))

        let applied = await waitUntil { h.server.gatewayLastSeq(for: "sess-1") == 4 }
        XCTAssertTrue(applied)
        let text = h.server.currentSessionViewModel?.chatMessages.map(\.content).joined(separator: " ") ?? ""
        XCTAssertTrue(text.contains("two") && text.contains("three") && text.contains("four"), text)
        XCTAssertFalse(h.server.isReplayingGatewayHistory(sessionId: "sess-1"), "the replay has ended")
        XCTAssertEqual(subscribeRequests(h.connection).count, 1, "no gap, so no second subscribe")
    }

    /// The person opens another session before the answer: the tail was never shown, so the next open is cold.
    func testAnAnswerForASessionThatIsNoLongerOpenLeavesItCold() async throws {
        let h = try await makeHarness()
        h.server.openSession("sess-1")
        let first = await waitUntil { self.subscribeRequests(h.connection).count == 1 }
        XCTAssertTrue(first)
        h.server.openSession("sess-2")
        let second = await waitUntil { self.subscribeRequests(h.connection).count == 2 }
        XCTAssertTrue(second)
        respond(try XCTUnwrap(subscribeRequests(h.connection).first?["id"] as? Int), tailAnswer(state: [planState()]), on: h.connection)
        try? await Task.sleep(nanoseconds: 200_000_000)
        XCTAssertEqual(h.server.gatewayLastSeq(for: "sess-1"), 0)

        h.server.openSession("sess-1")
        let third = await waitUntil { self.subscribeRequests(h.connection).count == 3 }
        XCTAssertTrue(third)
        let params = subscribeParams(try XCTUnwrap(subscribeRequests(h.connection).last))
        XCTAssertEqual(params["afterSeq"] as? Int, 0)
        XCTAssertEqual(params["tailTurns"] as? Int, 5)
    }

    /// A turn start, logged as the gateway logs it: the person's prompt becomes a user message.
    private func turnEvent(_ seq: Int, text: String) -> WebSocketEvent {
        let message: [String: Any] = ["jsonrpc": "2.0", "method": "_acpcode/turn_started",
                                      "params": ["sessionId": "sess-1", "prompt": [["type": "text", "text": text]]]]
        let params: [String: Any] = ["sessionId": "sess-1", "seq": seq, "message": message]
        let data = try! JSONSerialization.data(withJSONObject: ["jsonrpc": "2.0", "method": GatewayEvent.method, "params": params])
        return .text(String(decoding: data, as: UTF8.self))
    }

    /// "Load earlier" rebuilds the history from the log. Each row built from the same event keeps its id, so the
    /// row the person was reading is still there and the list keeps its place (goals plan 23.5, part D). The tail
    /// starts at a turn, so the boundary row is a prompt, which is never merged into an earlier reply.
    func testLoadEarlierKeepsTheIdOfEveryRowTheReaderHad() async throws {
        // The log: 1 prompt "one", 2 reply, 3 prompt "two", 4 reply "three". The first open loads from 3.
        let h = try await makeHarness()
        try await openTail(h, fromSeq: 3, turnsBefore: 1)
        _ = await waitUntil { h.server.gatewayLastSeq(for: "sess-1") == 2 }
        h.connection.enqueue(turnEvent(3, text: "two"))
        h.connection.enqueue(eventNotification(4, text: "three"))
        _ = await waitUntil { h.server.gatewayLastSeq(for: "sess-1") == 4 }
        let before = h.server.currentSessionViewModel?.chatMessages ?? []
        XCTAssertEqual(before.map(\.content), ["two", "three"])

        h.server.loadEarlierGatewayHistory("sess-1")
        let second = await waitUntil { self.subscribeRequests(h.connection).count == 2 }
        XCTAssertTrue(second)
        respond(try XCTUnwrap(subscribeRequests(h.connection).last?["id"] as? Int),
                tailAnswer(headSeq: 4, fromSeq: 1, turnsBefore: 0), on: h.connection)
        h.connection.enqueue(turnEvent(1, text: "one"))
        h.connection.enqueue(eventNotification(2, text: "reply"))
        h.connection.enqueue(turnEvent(3, text: "two"))
        h.connection.enqueue(eventNotification(4, text: "three"))
        let rebuilt = await waitUntil { h.server.currentSessionViewModel?.chatMessages.count == 4 }
        XCTAssertTrue(rebuilt)

        let after = h.server.currentSessionViewModel?.chatMessages ?? []
        XCTAssertEqual(after.map(\.content), ["one", "reply", "two", "three"])
        let afterIds = Set(after.map(\.id))
        XCTAssertTrue(before.allSatisfy { afterIds.contains($0.id) }, "the rows the reader had keep their ids")

        // The rows the list shows: the same entry ids for the same messages, so the first visible row is found again.
        let mapper = ChatEntryMapper()
        let beforeEntries = Set(mapper.entries(from: before).map(\.id))
        let afterEntries = Set(mapper.entries(from: after).map(\.id))
        XCTAssertTrue(beforeEntries.isSubset(of: afterEntries))
    }
}
