import ACP
import ACPClient
import Foundation
import Testing
@testable import ACPCode

/// The old phone list is read only to move or delete entries (simplify 4.2). Removing one entry keeps the others.
@MainActor
struct LegacyPhoneMCPTests {
    private func writeList(serverId: UUID, entries: [[String: Any]]) throws {
        let url = LegacyPhoneMCPStore.fileURL(serverId: serverId)
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        let data = try JSONSerialization.data(withJSONObject: ["servers": entries])
        try data.write(to: url)
    }

    private func entry(_ name: String, url: String) -> [String: Any] {
        ["id": UUID().uuidString, "name": name, "transport": "http", "url": url,
         "headerNames": [String](), "envNames": [String](), "isEnabled": true]
    }

    private struct Refused: Error {}

    /// Writes an entry with one header value and one variable value, stored as the old list stored them.
    private func writeEntryWithValues(serverId: UUID) throws -> (id: UUID, items: [UUID]) {
        let id = UUID()
        try writeList(serverId: serverId, entries: [
            ["id": id.uuidString, "name": "Docs", "transport": "http", "url": "https://docs.example.com/mcp",
             "headerNames": ["Authorization"], "envNames": ["TOKEN"], "isEnabled": true],
        ])
        let items = [LegacyPhoneMCPValues.itemId(entryId: id, kind: "header", name: "Authorization"),
                     LegacyPhoneMCPValues.itemId(entryId: id, kind: "env", name: "TOKEN")]
        for item in items { try keychain.set("throwaway-value", serverId: item, field: .token) }
        return (id, items)
    }

    private var keychain: KeychainStore { KeychainStore(service: LegacyPhoneMCPValues.service) }

    private func stored(_ items: [UUID]) throws -> [String?] {
        try items.map { try keychain.get(serverId: $0, field: .token) }
    }

    @Test func removingAnEntryRemovesItsKeychainValues() throws {
        let serverId = UUID()
        let entry = try writeEntryWithValues(serverId: serverId)
        #expect(try stored(entry.items) == ["throwaway-value", "throwaway-value"])
        try LegacyPhoneMCPStore.remove(entry.id, serverId: serverId)
        #expect(try stored(entry.items) == [nil, nil])
    }

    @Test func removingEverythingRemovesTheKeychainValues() throws {
        let serverId = UUID()
        let entry = try writeEntryWithValues(serverId: serverId)
        try LegacyPhoneMCPStore.removeAll(serverId: serverId)
        #expect(try stored(entry.items) == [nil, nil])
    }

    @Test func anEntryWhoseValuesCannotBeDeletedStaysListed() throws {
        let serverId = UUID()
        let entry = try writeEntryWithValues(serverId: serverId)
        defer { try? LegacyPhoneMCPStore.removeAll(serverId: serverId) }
        #expect(throws: Refused.self) {
            try LegacyPhoneMCPStore.remove(entry.id, serverId: serverId) { _ in throw Refused() }
        }
        // Listed still, so the delete can be tried again and no value is left that nothing points to.
        #expect(LegacyPhoneMCPStore.entries(serverId: serverId).map(\.id) == [entry.id])
    }

    @Test func deletingAGatewayServerRemovesItsOldListValuesAndApprovalPins() throws {
        let serverId = UUID()
        let entry = try writeEntryWithValues(serverId: serverId)
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent("legacy-\(serverId.uuidString)")
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: directory) }
        let storage = SessionStorage(
            container: PersistenceController(storeURL: directory.appendingPathComponent("ACPCode.sqlite")).container,
            keychain: KeychainStore(service: "com.acpcode.tests.legacy.\(serverId.uuidString)")
        )
        DeviceApprovalPins(gatewayID: "0123456789abcdef0123456789abcdef", deviceID: "phone").save(serverId: serverId)
        RunnerControlMemory.save(.object(["modes": .object(["currentModeId": .string("a"), "availableModes": .array([
            .object(["id": .string("a"), "name": .string("A")])])])]), serverId: serverId, runnerId: "r")
        #expect(RunnerControlMemory.offer(serverId: serverId, runnerId: "r") != nil)

        storage.deleteServer(id: serverId)

        #expect(DeviceApprovalPins.load(serverId: serverId) == nil)
        #expect(RunnerControlMemory.offer(serverId: serverId, runnerId: "r") == nil)
        #expect(try stored(entry.items) == [nil, nil])
        #expect(LegacyPhoneMCPStore.entries(serverId: serverId).isEmpty)
    }

    @Test func aMissingListHasNoEntries() {
        #expect(LegacyPhoneMCPStore.entries(serverId: UUID()).isEmpty)
    }

    @Test func removingOneEntryKeepsTheOthers() throws {
        let serverId = UUID()
        defer { try? LegacyPhoneMCPStore.removeAll(serverId: serverId) }
        try writeList(serverId: serverId, entries: [
            entry("Docs", url: "https://docs.example.com/mcp"),
            entry("Mail", url: "https://mail.example.com/mcp"),
        ])
        let before = LegacyPhoneMCPStore.entries(serverId: serverId)
        #expect(before.map(\.name) == ["Docs", "Mail"])
        try LegacyPhoneMCPStore.remove(before[0].id, serverId: serverId)
        #expect(LegacyPhoneMCPStore.entries(serverId: serverId).map(\.name) == ["Mail"])
    }

    @Test func removingTheLastEntryRemovesTheFile() throws {
        let serverId = UUID()
        try writeList(serverId: serverId, entries: [entry("Docs", url: "https://docs.example.com/mcp")])
        let only = try #require(LegacyPhoneMCPStore.entries(serverId: serverId).first)
        try LegacyPhoneMCPStore.remove(only.id, serverId: serverId)
        #expect(!FileManager.default.fileExists(atPath: LegacyPhoneMCPStore.fileURL(serverId: serverId).path))
    }

    @Test func deletingTheServerRemovesItsList() throws {
        let serverId = UUID()
        try writeList(serverId: serverId, entries: [entry("Docs", url: "https://docs.example.com/mcp")])
        try LegacyPhoneMCPStore.deleteStoredData(serverId: serverId)
        #expect(LegacyPhoneMCPStore.entries(serverId: serverId).isEmpty)
    }

    @Test func aMovedEntryKeepsItsDefaultSwitch() {
        let legacy = LegacyPhoneMCPEntry(id: UUID(), name: "Docs", isHTTP: true, url: "https://docs.example.com/mcp",
                                         command: nil, args: [], headerNames: [], envNames: [], isEnabled: false)
        #expect(GatewayMCPPhoneMove.draft(from: legacy).defaultEnabled == false)
    }

    /// Nothing on the old list is sent any more, so its copy must not speak of what happens in a session.
    @Test func theAlreadyThereNoteDoesNotPromiseThatTheOldCopyIsStillUsed() {
        #expect(!GatewayMCPAdminCopyText.alsoOnGateway.localizedCaseInsensitiveContains("session"))
    }
}
