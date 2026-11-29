import ACP
import ACPClient
import XCTest
@testable import ACPCode

/// P1.4 of docs/design/text-performance-plan.md: cheap session bumps while streaming, and a capped `updates` log.
@MainActor
final class SessionBumpThrottleTests: XCTestCase {
    private let server = UUID()
    private let t0 = Date(timeIntervalSince1970: 10_000)

    // MARK: the decision

    func testFirstBumpAlwaysRuns() {
        var throttle = SessionBumpThrottle(interval: 3)
        XCTAssertTrue(throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0, force: false))
    }

    func testRepeatWhileFirstAndRecentIsSkipped() {
        var throttle = SessionBumpThrottle(interval: 3)
        _ = throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0, force: false)
        XCTAssertFalse(throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0.addingTimeInterval(1), force: false))
        XCTAssertEqual(throttle.performedCount, 1)
        XCTAssertEqual(throttle.skippedCount, 1)
    }

    func testRepeatAfterTheIntervalRunsAgain() {
        var throttle = SessionBumpThrottle(interval: 3)
        _ = throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0, force: false)
        XCTAssertTrue(throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0.addingTimeInterval(3), force: false))
        // The window is measured from the last run.
        XCTAssertFalse(throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0.addingTimeInterval(4), force: false))
    }

    func testSessionNotFirstAlwaysRuns() {
        var throttle = SessionBumpThrottle(interval: 3)
        _ = throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0, force: false)
        XCTAssertTrue(throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: false, now: t0.addingTimeInterval(1), force: false))
    }

    func testForceAlwaysRuns() {
        var throttle = SessionBumpThrottle(interval: 3)
        _ = throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0, force: false)
        XCTAssertTrue(throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0.addingTimeInterval(1), force: true))
    }

    func testSessionsAndServersAreIndependent() {
        var throttle = SessionBumpThrottle(interval: 3)
        _ = throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0, force: false)
        XCTAssertTrue(throttle.shouldPerform(serverId: server, sessionId: "b", isFirstInList: true, now: t0.addingTimeInterval(1), force: false))
        XCTAssertTrue(throttle.shouldPerform(serverId: UUID(), sessionId: "a", isFirstInList: true, now: t0.addingTimeInterval(1), force: false))
    }

    func testAClockStepBackwardsDoesNotSkip() {
        var throttle = SessionBumpThrottle(interval: 3)
        _ = throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0, force: false)
        XCTAssertTrue(throttle.shouldPerform(serverId: server, sessionId: "a", isFirstInList: true, now: t0.addingTimeInterval(-60), force: false))
    }

    // MARK: through AppViewModel

    private func makeModel() throws -> (AppViewModel, ServerViewModel) {
        let suite = "SessionBumpThrottleTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        let model = AppViewModel(storage: .inMemory(), defaults: defaults, shouldStartNetworkMonitoring: false, shouldConnectOnStartup: false)
        model.addServer(name: "Local", scheme: "ws", host: "localhost:1234", token: "", cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "/tmp")
        let server = try XCTUnwrap(model.selectedServerViewModel)
        server.sessionSummaries = [
            SessionSummary(id: "other", title: "Other", cwd: "/tmp", updatedAt: Date(timeIntervalSince1970: 5_000)),
            SessionSummary(id: "mine", title: "Mine", cwd: "/tmp", updatedAt: Date(timeIntervalSince1970: 1_000)),
        ]
        server.sessionId = "mine"
        return (model, server)
    }

    private func chunk(_ session: String, _ text: String) -> ACP.Value {
        .object(["sessionId": .string(session), "update": .object(["sessionUpdate": .string("agent_message_chunk"), "content": .object(["type": .string("text"), "text": .string(text)])])])
    }

    func testAStreamOfChunksBumpsOnceAndMovesTheSessionFirst() throws {
        let (model, server) = try makeModel()

        for index in 0..<50 { model.handleChatUpdate(chunk("mine", "t\(index) ")) }

        XCTAssertEqual(server.sessionSummaries.first?.id, "mine")
        XCTAssertEqual(model.sessionBumpThrottle.performedCount, 1, "the first chunk bumps")
        XCTAssertEqual(model.sessionBumpThrottle.skippedCount, 49, "the other 49 repeat for the session that is already first")
    }

    func testABumpOfAnotherSessionStillRuns() throws {
        let (model, server) = try makeModel()
        model.handleChatUpdate(chunk("mine", "a"))
        XCTAssertEqual(server.sessionSummaries.first?.id, "mine")

        server.sessionId = "other"
        model.handleChatUpdate(chunk("other", "b"))

        XCTAssertEqual(server.sessionSummaries.first?.id, "other")
        XCTAssertEqual(model.sessionBumpThrottle.performedCount, 2)
    }

    func testFinishGatewayReplayAlwaysBumps() throws {
        let (model, server) = try makeModel()
        model.handleChatUpdate(chunk("mine", "a"))
        let firstStamp = try XCTUnwrap(server.sessionSummaries.first?.updatedAt)
        XCTAssertEqual(model.sessionBumpThrottle.performedCount, 1)

        model.finishGatewayReplay(sessionId: "mine")

        XCTAssertEqual(model.sessionBumpThrottle.performedCount, 2, "the replay-end bump is forced even inside the interval")
        XCTAssertEqual(model.sessionBumpThrottle.skippedCount, 0)
        XCTAssertGreaterThanOrEqual(try XCTUnwrap(server.sessionSummaries.first?.updatedAt), firstStamp)
        XCTAssertEqual(server.sessionSummaries.first?.id, "mine")
    }

    // MARK: the log cap

    func testUpdateLogKeepsTheNewestLines() throws {
        let (model, _) = try makeModel()
        let cap = AppViewModel.maxUpdateLogLines

        for index in 0..<(cap + 100) { model.appendLogLineForTesting("line \(index)") }

        XCTAssertEqual(model.updates.count, cap)
        XCTAssertEqual(model.updates.last?.message, "line \(cap + 99)", "the newest line is kept")
        XCTAssertEqual(model.updates.first?.message, "line 100", "the oldest lines were dropped")
    }
}
