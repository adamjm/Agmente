import XCTest
@testable import ACPCode

/// P1.3 of docs/design/text-performance-plan.md.
@MainActor
final class GatewayReplayWindowTests: XCTestCase {
    func testIsNotOverWhileTheHeadIsUnknown() {
        let window = GatewayReplayWindow()
        XCTAssertFalse(window.isOver(lastSeq: 0))
        XCTAssertFalse(window.isOver(lastSeq: 500))
    }

    func testIsOverAtAndAfterTheHead() {
        var window = GatewayReplayWindow()
        window.setHead(10)
        XCTAssertFalse(window.isOver(lastSeq: 9))
        XCTAssertTrue(window.isOver(lastSeq: 10))
        XCTAssertTrue(window.isOver(lastSeq: 11))
    }

    func testAnEmptyLogIsOverAtOnce() {
        var window = GatewayReplayWindow()
        window.setHead(0)
        XCTAssertTrue(window.isOver(lastSeq: 0))
    }

    func testSaveChatStateWaitsWhileReplayingThenSavesOnce() {
        let delegate = CountingCacheDelegate()
        let viewModel = ACPSessionViewModel(dependencies: .init(getService: { nil }, append: { _ in }, logWire: { _, _ in }))
        viewModel.cacheDelegate = delegate
        let server = UUID()
        viewModel.setSessionContext(serverId: server, sessionId: "s")

        viewModel.isReplayingHistory = true
        for index in 0..<100 {
            viewModel.setChatMessages([ChatMessage(role: .user, content: "m\(index)", isStreaming: false)])
            viewModel.saveChatState()
        }
        XCTAssertEqual(delegate.saveCount, 0, "no save while history is applied")
        XCTAssertEqual(delegate.persistCount, 0)

        viewModel.isReplayingHistory = false
        viewModel.saveChatState()
        XCTAssertEqual(delegate.saveCount, 1)
        XCTAssertEqual(delegate.persistCount, 1)
        XCTAssertEqual(delegate.lastSaved.last?.content, "m99", "the one save carries the final state")
    }

    private final class CountingCacheDelegate: ACPSessionCacheDelegate {
        var saveCount = 0
        var persistCount = 0
        var lastSaved: [ChatMessage] = []

        func saveMessages(_ messages: [ChatMessage], for serverId: UUID, sessionId: String) { saveCount += 1; lastSaved = messages }
        func loadMessages(for serverId: UUID, sessionId: String) -> [ChatMessage]? { nil }
        func saveStopReason(_ reason: String, for serverId: UUID, sessionId: String) {}
        func loadStopReason(for serverId: UUID, sessionId: String) -> String? { nil }
        func clearCache(for serverId: UUID, sessionId: String) {}
        func clearCache(for serverId: UUID) {}
        func migrateCache(serverId: UUID, from placeholderId: String, to resolvedId: String) {}
        func hasCachedMessages(serverId: UUID, sessionId: String) -> Bool { false }
        func getLastMessagePreview(for serverId: UUID, sessionId: String) -> String? { nil }
        func loadChatFromStorage(sessionId: String, serverId: UUID) -> [ChatMessage] { [] }
        func persistChatToStorage(serverId: UUID, sessionId: String) { persistCount += 1 }
    }
}
