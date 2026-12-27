import XCTest
@testable import ACPCode

@MainActor
final class SessionStorageTests: XCTestCase {
    func testEmptyWorkingDirectoryDoesNotPersistRootForLocalOnlyAgents() {
        let storage = SessionStorage.inMemory()
        let serverId = UUID()
        let server = ACPServerConfiguration(
            id: serverId,
            name: "Local-only",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            cfAccessClientId: "",
            cfAccessClientSecret: "",
            workingDirectory: "   "
        )

        XCTAssertNoThrow(try try! storage.saveServer(server))

        let stored = storage.fetchServers()
        XCTAssertEqual(stored.count, 1)
        XCTAssertEqual(stored.first?.id, serverId)
        XCTAssertEqual(stored.first?.workingDirectory, "")
        XCTAssertTrue(storage.fetchUsedWorkingDirectories(forServerId: serverId).isEmpty)
    }

    private struct StoreRefused: Error {}

    private func paired(_ id: UUID = UUID(), token: String, host: String = "gateway.example:8443") -> ACPServerConfiguration {
        ACPServerConfiguration(id: id, name: "Paired", scheme: "wss", host: host, token: token,
                               cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "")
    }

    /// A server that cannot be saved says so, and nothing is left behind. A pairing relies on this to undo the key and
    /// pins it made (simplify stage 3). Before, the error was swallowed and the pairing said "Paired".
    func testSaveServerThrowsAndLeavesNothingWhenTheStoreRefuses() throws {
        var refuse = true
        let storage = SessionStorage.inMemory(beforeServerCommit: { if refuse { throw StoreRefused() } })
        let server = paired(token: "secret-token")

        XCTAssertThrowsError(try storage.saveServer(server))
        XCTAssertTrue(storage.fetchServers().isEmpty)
        XCTAssertNil(try storage.keychain.get(serverId: server.id, field: .token), "the token of a server that is not saved")

        // The refused record must not come along with the next save.
        refuse = false
        let other = paired(token: "other-token", host: "other.example:8443")
        try storage.saveServer(other)
        XCTAssertEqual(storage.fetchServers().map(\.id), [other.id])
    }

    func testARefusedChangeKeepsTheServerAndItsOldToken() throws {
        var refuse = false
        let storage = SessionStorage.inMemory(beforeServerCommit: { if refuse { throw StoreRefused() } })
        let id = UUID()
        try storage.saveServer(paired(id, token: "old-token"))

        refuse = true
        XCTAssertThrowsError(try storage.saveServer(paired(id, token: "new-token", host: "moved.example:8443")))

        let stored = storage.fetchServers()
        XCTAssertEqual(stored.map(\.token), ["old-token"])
        XCTAssertEqual(stored.map(\.host), ["gateway.example:8443"])
    }

    /// The pairing's writer is the app's model: what it cannot save must not appear in the list.
    func testAPairedServerTheAppCannotSaveIsNotListed() {
        let storage = SessionStorage.inMemory(beforeServerCommit: { throw StoreRefused() })
        let suite = "SessionStorageTests-\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let model = AppViewModel(storage: storage, defaults: defaults,
                                 shouldStartNetworkMonitoring: false, shouldConnectOnStartup: false)

        XCTAssertThrowsError(try model.addPairedServer(id: UUID(), name: "Work Mac", host: "gateway.example:8443",
                                                       token: "secret-token", clientIdentity: nil))
        XCTAssertTrue(model.servers.isEmpty)
    }
}
