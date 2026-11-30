import XCTest
import ACP
import ACPClient
@testable import ACPCode

// D-131: two main-thread costs found in the iPhone Air Time Profiler trace. The Server Logs line of a gateway history
// event is not built (logWire), and a session's lastActivity is parsed with one shared formatter.

private func session(_ id: String, project: String = "p", lastActivity: String) -> GatewaySession {
    GatewaySession(sessionId: id, projectId: project, title: id, status: .idle, lastActivity: lastActivity, headSeq: 0, unread: 0)
}

final class GatewayDatesTests: XCTestCase {
    func testTheGatewaysMillisecondFormatStillParses() {
        let parsed = session("a", lastActivity: "2026-11-05T12:34:51.638Z").lastActivityDate
        XCTAssertEqual(parsed?.timeIntervalSince1970 ?? 0, 1_793_882_091.638, accuracy: 0.001)
    }

    func testATextThatIsNotInTheFormatIsNil() {
        XCTAssertNil(session("a", lastActivity: "yesterday").lastActivityDate)
        XCTAssertNil(session("a", lastActivity: "2026-11-05T12:34:51Z").lastActivityDate, "no milliseconds: not the gateway's format")
    }

    func testParsingFromManyThreadsAtOnceGivesTheSameDate() {
        let text = "2026-11-05T12:34:51.638Z"
        let expected = session("a", lastActivity: text).lastActivityDate
        XCTAssertNotNil(expected)
        let lock = NSLock()
        var results: [Date?] = []
        DispatchQueue.concurrentPerform(iterations: 400) { _ in
            let date = session("a", lastActivity: text).lastActivityDate
            lock.lock(); results.append(date); lock.unlock()
        }
        XCTAssertEqual(results.count, 400)
        XCTAssertTrue(results.allSatisfy { $0 == expected })
    }

    func testTheOrderOfSessionsAndProjectsIsUnchangedByTheSingleParse() {
        let projects = [GatewayProject(id: "p-old", name: "Old", path: "/o", defaultMode: nil),
                        GatewayProject(id: "p-new", name: "New", path: "/n", defaultMode: nil),
                        GatewayProject(id: "p-none", name: "None", path: "/x", defaultMode: nil)]
        let sessions = [
            session("s1", project: "p-old", lastActivity: "2026-11-05T10:00:00.000Z"),
            session("s2", project: "p-old", lastActivity: "2026-11-05T11:00:00.000Z"),
            session("s3", project: "p-new", lastActivity: "2026-11-06T09:00:00.000Z"),
            session("s4", project: "p-new", lastActivity: "garbage"),
            session("s5", project: "p-ghost", lastActivity: "2026-11-01T00:00:00.000Z"),
            session("s6", project: "p-ghost", lastActivity: "2026-11-01T00:00:00.000Z"),
        ]
        let sections = GatewayHomeLayout.sections(projects: projects, sessions: sessions)
        XCTAssertEqual(sections.map(\.id), ["p-new", "p-old", "p-none", "other"])
        XCTAssertEqual(sections[0].sessions.map(\.sessionId), ["s3", "s4"], "an unparsable date sorts last")
        XCTAssertEqual(sections[1].sessions.map(\.sessionId), ["s2", "s1"])
        XCTAssertEqual(sections[3].sessions.map(\.sessionId), ["s5", "s6"], "equal dates fall back to the session id")
    }
}

/// `logWire` on a gateway history event: one summary line for the replay, then none, and a live event is logged in full.
@MainActor
final class WireLogReplayTests: XCTestCase {
    private final class Recording: WebSocketConnection, @unchecked Sendable {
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
        let connection: Recording
        func makeConnection(url: URL) -> WebSocketConnection { connection }
    }

    private struct Harness {
        let model: AppViewModel
        let server: ServerViewModel
        let connection: Recording
        let responder: Task<Void, Never>
    }

    private func respond(_ id: Int, _ result: ACP.Value, on connection: Recording) {
        guard let data = try? JSONEncoder().encode(ACPWireMessage.response(.init(id: .int(id), result: result))) else { return }
        connection.enqueue(.text(String(decoding: data, as: UTF8.self)))
    }

    private func waitUntil(_ condition: () -> Bool) async -> Bool {
        for _ in 0..<500 where !condition() { try? await Task.sleep(nanoseconds: 10_000_000) }
        return condition()
    }

    /// A gateway server whose subscribe answers `headSeq`.
    private func harness(headSeq: Int) async throws -> Harness {
        let connection = Recording()
        let client = ACPClient(configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil), socketProvider: Provider(connection: connection))
        let service = ACPService(client: client)
        let suite = "WireLogReplayTests.\(UUID().uuidString)"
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
        server.updateGatewayInfo(GatewayInfo(version: "0.3.0-dev", extensions: ["projects", "sessions", "approvals", "git"]))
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

    func testHistoryEventsWriteOneSummaryLineAndALiveEventIsLoggedInFull() async throws {
        let h = try await harness(headSeq: 3)
        defer { h.responder.cancel() }
        h.server.openSession("sess-1")
        _ = await waitUntil { h.connection.requests().contains { $0["method"] as? String == "_acpcode/sessions/subscribe" } }
        for seq in 1...3 { h.connection.enqueue(eventNotification(seq, text: "history-\(seq) ")) }
        h.connection.enqueue(eventNotification(4, text: "live-4"))
        _ = await waitUntil { h.model.updates.contains { $0.message.contains("live-4") } }

        let eventLines = h.model.updates.map(\.message).filter { $0.hasPrefix("← \(GatewayEvent.method)") }
        let replayLines = eventLines.filter { $0.contains("history replay") }
        XCTAssertEqual(replayLines.count, 1, "three history events give one summary line")
        XCTAssertFalse(eventLines.contains { $0.contains("history-") }, "no history payload is encoded into the log")
        XCTAssertEqual(eventLines.filter { $0.contains("live-4") }.count, 1, "a live event is still logged with its payload")

        let chat = try XCTUnwrap(h.model.sessionViewModel).chatMessages.map(\.content)
        XCTAssertEqual(chat, ["history-1 history-2 history-3 live-4"], "the chat is built exactly as before")
    }

    func testAnEventWithNoReplayRunningIsLoggedInFull() async throws {
        let h = try await harness(headSeq: 0)
        defer { h.responder.cancel() }
        h.server.openSession("sess-1")
        _ = await waitUntil { h.connection.requests().contains { $0["method"] as? String == "_acpcode/sessions/subscribe" } }
        _ = await waitUntil { h.server.gatewayLastSeq(for: "sess-1") == 0 && !h.server.isGatewayReplayPending(sessionId: "sess-1") }
        h.connection.enqueue(eventNotification(1, text: "live-1"))
        _ = await waitUntil { h.model.updates.contains { $0.message.contains("live-1") } }
        XCTAssertTrue(h.model.updates.contains { $0.message.hasPrefix("← \(GatewayEvent.method)") && $0.message.contains("live-1") })
        XCTAssertFalse(h.model.updates.contains { $0.message.contains("history replay") })
    }
}

// D-132: the outgoing subscribe gets a short Server Logs line, and any other request is logged in full unless its
// session's replay is pending.
extension WireLogReplayTests {
    func testTheOutgoingSubscribeIsOneShortLineAndOtherRequestsAreStillLoggedInFull() async throws {
        let h = try await harness(headSeq: 0)
        defer { h.responder.cancel() }
        h.server.openSession("sess-1")
        _ = await waitUntil { h.connection.requests().contains { $0["method"] as? String == "_acpcode/sessions/subscribe" } }
        _ = await waitUntil { h.model.updates.contains { $0.message.hasPrefix("→ _acpcode/sessions/subscribe") } }

        let subscribeLines = h.model.updates.map(\.message).filter { $0.hasPrefix("→ _acpcode/sessions/subscribe") }
        XCTAssertEqual(subscribeLines.count, 1)
        XCTAssertTrue(subscribeLines[0].contains("[sess-1, afterSeq 0]"), subscribeLines[0])
        XCTAssertTrue(subscribeLines[0].contains("payload omitted"), subscribeLines[0])
        XCTAssertFalse(subscribeLines[0].contains("\"afterSeq\""), "the request is not encoded into the log")

        let initializeLine = h.model.updates.map(\.message).first { $0.hasPrefix("→ initialize") }
        XCTAssertNotNil(initializeLine, "another request is logged")
        XCTAssertTrue(initializeLine?.contains("protocolVersion") == true, "and in full: \(initializeLine ?? "")")
    }
}

final class GatewayWireLogSummaryTests: XCTestCase {
    private func request(_ method: String, _ params: ACP.Value) -> ACP.AnyRequest {
        ACP.AnyRequest(id: .string("r1"), method: method, params: params)
    }

    func testASubscribeNamesTheSessionAndAfterSeq() {
        let line = GatewayWireLog.outgoingSummary(
            direction: "→",
            request: request("_acpcode/sessions/subscribe", .object(["sessionId": .string("abcdef0123456789"), "afterSeq": .int(42)])),
            replayPending: { _ in false })
        XCTAssertEqual(line, "→ _acpcode/sessions/subscribe [abcdef01, afterSeq 42]: payload omitted")
    }

    func testASubscribeWithoutParamsStillGetsALine() {
        let line = GatewayWireLog.outgoingSummary(direction: "→", request: request("_acpcode/sessions/subscribe", .null), replayPending: { _ in false })
        XCTAssertEqual(line, "→ _acpcode/sessions/subscribe: payload omitted")
    }

    func testAnotherRequestIsNotSummarisedWhenNoReplayIsPending() {
        let read = request("_acpcode/sessions/read", .object(["sessionId": .string("s1"), "seq": .int(3)]))
        XCTAssertNil(GatewayWireLog.outgoingSummary(direction: "→", request: read, replayPending: { _ in false }))
        XCTAssertNil(GatewayWireLog.outgoingSummary(direction: "→", request: request("session/list", .object([:])), replayPending: { _ in true }),
                     "no session id: nothing to match a replay against")
    }

    func testARequestOfASessionWithAPendingReplayIsSummarised() {
        let read = request("_acpcode/sessions/read", .object(["sessionId": .string("session-1"), "seq": .int(3)]))
        let line = GatewayWireLog.outgoingSummary(direction: "→", request: read, replayPending: { $0 == "session-1" })
        XCTAssertEqual(line, "→ _acpcode/sessions/read [session-]: payload omitted during history replay")
        XCTAssertNil(GatewayWireLog.outgoingSummary(direction: "→", request: read, replayPending: { $0 == "other" }))
    }
}

final class GatewayDatesCacheAppTests: XCTestCase {
    private func session(_ id: String, project: String = "p", lastActivity: String) -> GatewaySession {
        GatewaySession(sessionId: id, projectId: project, title: id, status: .idle, lastActivity: lastActivity, headSeq: 0, unread: 0)
    }

    func testASectionHoldsTheNewestDateOfItsSessions() {
        let projects = [GatewayProject(id: "p", name: "P", path: "/p", defaultMode: nil),
                        GatewayProject(id: "empty", name: "Empty", path: "/e", defaultMode: nil)]
        let sessions = [session("a", lastActivity: "2026-11-05T10:00:00.000Z"),
                        session("b", lastActivity: "2026-11-05T12:00:00.500Z"),
                        session("c", lastActivity: "garbage"),
                        session("d", project: "ghost", lastActivity: "2026-11-01T00:00:00.000Z")]
        let sections = GatewayHomeLayout.sections(projects: projects, sessions: sessions)
        XCTAssertEqual(sections.map(\.id), ["p", "empty", "other"])
        XCTAssertEqual(sections[0].lastActivity, sessions[1].lastActivityDate)
        XCTAssertNil(sections[1].lastActivity, "a project with no sessions has no activity")
        XCTAssertEqual(sections[2].lastActivity, sessions[3].lastActivityDate, "the Other section too")
    }

    func testTheOriginalInitialiserStillComputesTheSameDate() {
        let sessions = [session("a", lastActivity: "2026-11-05T10:00:00.000Z"), session("b", lastActivity: "2026-11-06T10:00:00.000Z")]
        let built = GatewayProjectSection(project: nil, sessions: sessions)
        XCTAssertEqual(built.lastActivity, sessions[1].lastActivityDate)
        XCTAssertEqual(built, GatewayProjectSection(project: nil, sessions: sessions, lastActivity: sessions[1].lastActivityDate))
        XCTAssertEqual(GatewayProjectSection(project: nil, sessions: []).lastActivity, nil)
    }

    func testRepeatedCallsGiveTheSameSectionsAndSearchStillFilters() {
        let projects = [GatewayProject(id: "p", name: "Alpha", path: "/p", defaultMode: nil)]
        let sessions = [session("a", lastActivity: "2026-11-05T10:00:00.000Z"), session("b", lastActivity: "2026-11-05T11:00:00.000Z")]
        let first = GatewayHomeLayout.sections(projects: projects, sessions: sessions)
        for _ in 0..<50 { XCTAssertEqual(GatewayHomeLayout.sections(projects: projects, sessions: sessions), first) }
        XCTAssertEqual(GatewayHomeLayout.sections(projects: projects, sessions: sessions, search: "zzz"), [])
        XCTAssertEqual(GatewayHomeLayout.sections(projects: projects, sessions: sessions, search: "alpha").first?.sessions.map(\.sessionId), ["b", "a"])
    }
}
