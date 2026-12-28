import XCTest
import ACPClient
@testable import ACPCode

/// P1.1 of docs/design/text-performance-plan.md, through the real `AppViewModel` delegate and in-memory Core Data.
@MainActor
final class ChatPersistenceThrottleTests: XCTestCase {
    private func makeModel() -> (AppViewModel, SessionStorage, UUID) {
        let suite = "ChatPersistenceThrottleTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        let storage = SessionStorage.inMemory()
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        let model = AppViewModel(storage: storage, defaults: defaults, connectionManager: manager, shouldStartNetworkMonitoring: false, shouldConnectOnStartup: false)
        let serverId = UUID()
        try! storage.saveServer(ACPServerConfiguration(
            id: serverId, name: "Local", scheme: "ws", host: "localhost:1234", token: "",
            cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "/tmp", serverType: .acp
        ))
        storage.saveSession(StoredSessionInfo(sessionId: "s1", title: nil, cwd: "/tmp", updatedAt: nil), forServerId: serverId)
        return (model, storage, serverId)
    }

    private func streamingChat(text: String) -> [ChatMessage] {
        [
            ChatMessage(role: .user, content: "hi", isStreaming: false),
            ChatMessage(role: .assistant, content: text, isStreaming: true, segments: [AssistantSegment(kind: .message, text: text)]),
        ]
    }

    func testStreamingChunksDoNotWriteStorageUntilFlushed() {
        let (model, storage, serverId) = makeModel()
        for index in 0..<200 {
            model.saveMessages(streamingChat(text: "chunk \(index)"), for: serverId, sessionId: "s1")
            model.persistChatToStorage(serverId: serverId, sessionId: "s1")
        }
        XCTAssertEqual(model.chatPersistence.writeCount, 0, "a streaming burst must not write per chunk")
        XCTAssertTrue(model.chatPersistence.hasPending(serverId: serverId, sessionId: "s1"))
        XCTAssertTrue(storage.fetchMessages(forSessionId: "s1", serverId: serverId).isEmpty)

        model.flushChatPersistence()

        XCTAssertEqual(model.chatPersistence.writeCount, 1)
        // The streaming message is not stored, as before; the finished user message is.
        XCTAssertEqual(storage.fetchMessages(forSessionId: "s1", serverId: serverId).map(\.content), ["hi"])
    }

    func testTurnEndWritesAtOnceWithTheFinalText() {
        let (model, storage, serverId) = makeModel()
        model.saveMessages(streamingChat(text: "partial"), for: serverId, sessionId: "s1")
        model.persistChatToStorage(serverId: serverId, sessionId: "s1")
        XCTAssertEqual(model.chatPersistence.writeCount, 0)

        var done = streamingChat(text: "the whole answer")
        done[1].isStreaming = false
        model.saveMessages(done, for: serverId, sessionId: "s1")
        model.persistChatToStorage(serverId: serverId, sessionId: "s1")

        XCTAssertEqual(model.chatPersistence.writeCount, 1)
        XCTAssertFalse(model.chatPersistence.hasPending(serverId: serverId, sessionId: "s1"), "the turn-end write replaces the timer")
        XCTAssertEqual(storage.fetchMessages(forSessionId: "s1", serverId: serverId).map(\.content), ["hi", "the whole answer"])
    }

    func testLoadFromStorageSeesAPendingWrite() {
        let (model, _, serverId) = makeModel()
        model.saveMessages(streamingChat(text: "partial"), for: serverId, sessionId: "s1")
        model.persistChatToStorage(serverId: serverId, sessionId: "s1")

        let loaded = model.loadChatFromStorage(sessionId: "s1", serverId: serverId)

        XCTAssertEqual(loaded.map(\.content), ["hi"], "reading a session flushes its pending write first")
    }

    func testClearingTheCacheDropsThePendingWrite() {
        let (model, storage, serverId) = makeModel()
        model.saveMessages(streamingChat(text: "partial"), for: serverId, sessionId: "s1")
        model.persistChatToStorage(serverId: serverId, sessionId: "s1")

        model.clearCache(for: serverId, sessionId: "s1")
        model.flushChatPersistence()

        XCTAssertEqual(model.chatPersistence.writeCount, 0)
        XCTAssertTrue(storage.fetchMessages(forSessionId: "s1", serverId: serverId).isEmpty)
    }

    func testAnotherSessionOnScreenDoesNotChangeWhatIsWritten() {
        // The write reads the cache of its own session, not the session on screen.
        let (model, storage, serverId) = makeModel()
        storage.saveSession(StoredSessionInfo(sessionId: "s2", title: nil, cwd: "/tmp", updatedAt: nil), forServerId: serverId)
        model.saveMessages(streamingChat(text: "partial"), for: serverId, sessionId: "s1")
        model.persistChatToStorage(serverId: serverId, sessionId: "s1")
        model.saveMessages([ChatMessage(role: .user, content: "other", isStreaming: false)], for: serverId, sessionId: "s2")
        model.persistChatToStorage(serverId: serverId, sessionId: "s2")

        model.flushChatPersistence()

        XCTAssertEqual(storage.fetchMessages(forSessionId: "s1", serverId: serverId).map(\.content), ["hi"])
        XCTAssertEqual(storage.fetchMessages(forSessionId: "s2", serverId: serverId).map(\.content), ["other"])
    }
}
