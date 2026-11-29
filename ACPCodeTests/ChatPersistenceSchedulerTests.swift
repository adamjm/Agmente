import XCTest
@testable import ACPCode

/// P1.1 of docs/design/text-performance-plan.md: a burst of chat-write requests becomes one write.
@MainActor
final class ChatPersistenceSchedulerTests: XCTestCase {
    private var writes: [(UUID, String)] = []

    private func makeScheduler(interval: TimeInterval = 0.05) -> ChatPersistenceScheduler {
        writes = []
        return ChatPersistenceScheduler(interval: interval) { [weak self] server, session in
            self?.writes.append((server, session))
        }
    }

    func testImmediateRequestWritesOnceAndNow() {
        let scheduler = makeScheduler()
        scheduler.request(serverId: UUID(), sessionId: "s", immediate: true)
        XCTAssertEqual(writes.count, 1)
        XCTAssertEqual(scheduler.pendingCount, 0)
    }

    func testBurstOfStreamingRequestsMakesOneWrite() async throws {
        let scheduler = makeScheduler()
        let server = UUID()
        for _ in 0..<500 {
            scheduler.request(serverId: server, sessionId: "s", immediate: false)
        }
        XCTAssertEqual(writes.count, 0, "nothing is written before the interval ends")
        XCTAssertTrue(scheduler.hasPending(serverId: server, sessionId: "s"))
        try await Task.sleep(nanoseconds: 300_000_000)
        XCTAssertEqual(writes.count, 1)
        XCTAssertFalse(scheduler.hasPending(serverId: server, sessionId: "s"))
    }

    func testImmediateRequestAfterStreamingRequestsWritesOnceAndDropsTheTimer() async throws {
        let scheduler = makeScheduler()
        let server = UUID()
        scheduler.request(serverId: server, sessionId: "s", immediate: false)
        scheduler.request(serverId: server, sessionId: "s", immediate: true) // the turn ended
        XCTAssertEqual(writes.count, 1)
        try await Task.sleep(nanoseconds: 300_000_000)
        XCTAssertEqual(writes.count, 1, "the cancelled timer must not write again")
    }

    func testFlushWritesOnlyWhenPending() {
        let scheduler = makeScheduler(interval: 60)
        let server = UUID()
        scheduler.flush(serverId: server, sessionId: "s")
        XCTAssertEqual(writes.count, 0)
        scheduler.request(serverId: server, sessionId: "s", immediate: false)
        scheduler.flush(serverId: server, sessionId: "s")
        XCTAssertEqual(writes.count, 1)
        XCTAssertEqual(scheduler.pendingCount, 0)
    }

    func testFlushAllWritesEverySession() {
        let scheduler = makeScheduler(interval: 60)
        let server = UUID()
        scheduler.request(serverId: server, sessionId: "a", immediate: false)
        scheduler.request(serverId: server, sessionId: "b", immediate: false)
        scheduler.flushAll()
        XCTAssertEqual(Set(writes.map(\.1)), ["a", "b"])
        XCTAssertEqual(scheduler.pendingCount, 0)
    }

    func testCancelDropsPendingWrite() async throws {
        let scheduler = makeScheduler()
        let server = UUID()
        scheduler.request(serverId: server, sessionId: "s", immediate: false)
        scheduler.cancel(serverId: server, sessionId: "s")
        try await Task.sleep(nanoseconds: 300_000_000)
        XCTAssertEqual(writes.count, 0)
    }

    func testCancelAllOnlyDropsThatServer() {
        let scheduler = makeScheduler(interval: 60)
        let a = UUID(), b = UUID()
        scheduler.request(serverId: a, sessionId: "s", immediate: false)
        scheduler.request(serverId: b, sessionId: "s", immediate: false)
        scheduler.cancelAll(serverId: a)
        XCTAssertFalse(scheduler.hasPending(serverId: a, sessionId: "s"))
        XCTAssertTrue(scheduler.hasPending(serverId: b, sessionId: "s"))
        scheduler.flushAll()
    }
}
