import CoreData
import XCTest
@testable import ACPCode

/// P1.2 of docs/design/text-performance-plan.md: `saveMessages` upserts instead of delete-all + re-insert.
@MainActor
final class SessionStorageIncrementalSaveTests: XCTestCase {
    private func makeStorage() -> (SessionStorage, UUID) {
        let storage = SessionStorage.inMemory()
        let serverId = UUID()
        try! storage.saveServer(ACPServerConfiguration(
            id: serverId, name: "Local", scheme: "ws", host: "localhost:1234", token: "",
            cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "/tmp", serverType: .acp
        ))
        storage.saveSession(StoredSessionInfo(sessionId: "s1", title: nil, cwd: "/tmp", updatedAt: nil), forServerId: serverId)
        return (storage, serverId)
    }

    private func message(_ content: String, role: String = "assistant", id: UUID = UUID(), segments: Data? = nil) -> StoredMessageInfo {
        StoredMessageInfo(messageId: id, role: role, content: content, createdAt: Date(timeIntervalSince1970: 1_000), segmentsData: segments)
    }

    func testFirstSaveInsertsEverythingInOrder() {
        let (storage, serverId) = makeStorage()
        let messages = [message("a", role: "user"), message("b"), message("c")]

        let result = storage.saveMessages(messages, forSessionId: "s1", serverId: serverId)

        XCTAssertEqual(result, SessionStorage.SaveMessagesResult(inserted: 3, updated: 0, deleted: 0, unchanged: 0))
        XCTAssertEqual(storage.fetchMessages(forSessionId: "s1", serverId: serverId), messages)
    }

    func testUnchangedRowsAreNotRewritten() {
        let (storage, serverId) = makeStorage()
        let messages = [message("a", role: "user"), message("b"), message("c")]
        storage.saveMessages(messages, forSessionId: "s1", serverId: serverId)

        var saves = 0
        let token = NotificationCenter.default.addObserver(forName: .NSManagedObjectContextDidSave, object: nil, queue: nil) { _ in saves += 1 }
        defer { NotificationCenter.default.removeObserver(token) }

        let result = storage.saveMessages(messages, forSessionId: "s1", serverId: serverId)

        XCTAssertEqual(result, SessionStorage.SaveMessagesResult(inserted: 0, updated: 0, deleted: 0, unchanged: 3))
        XCTAssertEqual(saves, 0, "an identical save must not touch the store")
        XCTAssertEqual(storage.fetchMessages(forSessionId: "s1", serverId: serverId), messages)
    }

    func testOnlyTheChangedMessageIsUpdated() {
        let (storage, serverId) = makeStorage()
        let messages = [message("a", role: "user"), message("b"), message("c")]
        storage.saveMessages(messages, forSessionId: "s1", serverId: serverId)

        var changed = messages
        changed[2] = StoredMessageInfo(messageId: messages[2].messageId, role: "assistant", content: "c, longer", createdAt: messages[2].createdAt, segmentsData: Data([1, 2, 3]))
        let result = storage.saveMessages(changed, forSessionId: "s1", serverId: serverId)

        XCTAssertEqual(result, SessionStorage.SaveMessagesResult(inserted: 0, updated: 1, deleted: 0, unchanged: 2))
        let stored = storage.fetchMessages(forSessionId: "s1", serverId: serverId)
        XCTAssertEqual(stored, changed)
        XCTAssertEqual(stored[2].segmentsData, Data([1, 2, 3]))
    }

    func testAppendedMessageIsInsertedAndTheRestKept() {
        let (storage, serverId) = makeStorage()
        let messages = [message("a", role: "user"), message("b")]
        storage.saveMessages(messages, forSessionId: "s1", serverId: serverId)

        let more = messages + [message("c")]
        let result = storage.saveMessages(more, forSessionId: "s1", serverId: serverId)

        XCTAssertEqual(result, SessionStorage.SaveMessagesResult(inserted: 1, updated: 0, deleted: 0, unchanged: 2))
        XCTAssertEqual(storage.fetchMessages(forSessionId: "s1", serverId: serverId), more)
    }

    func testRemovedMessageIsDeleted() {
        let (storage, serverId) = makeStorage()
        let messages = [message("a", role: "user"), message("b"), message("c")]
        storage.saveMessages(messages, forSessionId: "s1", serverId: serverId)

        let fewer = [messages[0], messages[2]]
        let result = storage.saveMessages(fewer, forSessionId: "s1", serverId: serverId)

        // "c" moved from index 2 to 1, so its row is updated; "b" is deleted.
        XCTAssertEqual(result, SessionStorage.SaveMessagesResult(inserted: 0, updated: 1, deleted: 1, unchanged: 1))
        XCTAssertEqual(storage.fetchMessages(forSessionId: "s1", serverId: serverId), fewer)
    }

    func testSavingNothingClearsTheSession() {
        let (storage, serverId) = makeStorage()
        storage.saveMessages([message("a", role: "user"), message("b")], forSessionId: "s1", serverId: serverId)

        let result = storage.saveMessages([], forSessionId: "s1", serverId: serverId)

        XCTAssertEqual(result.deleted, 2)
        XCTAssertTrue(storage.fetchMessages(forSessionId: "s1", serverId: serverId).isEmpty)
    }

    func testReorderedMessagesKeepTheNewOrder() {
        let (storage, serverId) = makeStorage()
        let messages = [message("a", role: "user"), message("b"), message("c")]
        storage.saveMessages(messages, forSessionId: "s1", serverId: serverId)

        let reordered = [messages[2], messages[0], messages[1]]
        let result = storage.saveMessages(reordered, forSessionId: "s1", serverId: serverId)

        XCTAssertEqual(result.inserted, 0)
        XCTAssertEqual(result.deleted, 0)
        XCTAssertEqual(storage.fetchMessages(forSessionId: "s1", serverId: serverId), reordered)
    }

    func testReplacingAllMessagesWithNewIdsMatchesTheOldReplaceAllResult() {
        let (storage, serverId) = makeStorage()
        storage.saveMessages([message("a", role: "user"), message("b")], forSessionId: "s1", serverId: serverId)

        let replacement = [message("x", role: "user"), message("y"), message("z")]
        let result = storage.saveMessages(replacement, forSessionId: "s1", serverId: serverId)

        XCTAssertEqual(result, SessionStorage.SaveMessagesResult(inserted: 3, updated: 0, deleted: 2, unchanged: 0))
        XCTAssertEqual(storage.fetchMessages(forSessionId: "s1", serverId: serverId), replacement)
    }

    func testOtherSessionsAreNotTouched() {
        let (storage, serverId) = makeStorage()
        storage.saveSession(StoredSessionInfo(sessionId: "s2", title: nil, cwd: "/tmp", updatedAt: nil), forServerId: serverId)
        let other = [message("other", role: "user")]
        storage.saveMessages(other, forSessionId: "s2", serverId: serverId)

        storage.saveMessages([message("mine")], forSessionId: "s1", serverId: serverId)
        storage.saveMessages([], forSessionId: "s1", serverId: serverId)

        XCTAssertEqual(storage.fetchMessages(forSessionId: "s2", serverId: serverId), other)
    }

    func testUnknownSessionStoresNothing() {
        let (storage, serverId) = makeStorage()
        let result = storage.saveMessages([message("a")], forSessionId: "nope", serverId: serverId)
        XCTAssertEqual(result, SessionStorage.SaveMessagesResult())
    }
}
