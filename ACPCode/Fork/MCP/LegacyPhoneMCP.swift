import CryptoKit
import Foundation
import ACPClient

// What is left of the phone's own MCP server list (simplify 4.2). The list used to be sent with every session, and it
// is not any more: a session gets the gateway's servers only. This file reads the old list for one reason, so the owner
// can move each entry to the gateway, and deletes what is not moved. Nothing here sends anything to an agent.
//
// Values (header and variable values) are in the Keychain, one item each. A move types them again, so only a delete
// touches them: it removes the items with their entry.

/// One entry of the old list, as far as moving and deleting need it. No value is read.
struct LegacyPhoneMCPEntry: Equatable, Identifiable, Sendable {
    let id: UUID
    let name: String
    /// True for a web address, false for a local program.
    let isHTTP: Bool
    let url: String?
    let command: String?
    let args: [String]
    let headerNames: [String]
    let envNames: [String]
    let isEnabled: Bool
}

/// The old list's file, per gateway server (`Application Support/ACPCode/Fork/MCP/servers-<serverId>.json`).
enum LegacyPhoneMCPStore {
    /// Where the old list was kept. The same path the list used, so the entries are found where they were saved.
    static func fileURL(serverId: UUID) -> URL {
        let base = (try? FileManager.default.url(
            for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true
        )) ?? FileManager.default.temporaryDirectory
        return base
            .appendingPathComponent("ACPCode", isDirectory: true)
            .appendingPathComponent("Fork", isDirectory: true)
            .appendingPathComponent("MCP", isDirectory: true)
            .appendingPathComponent("servers-\(serverId.uuidString).json")
    }

    /// The entries left, in the order they were saved. Empty when there is no file or it cannot be read.
    static func entries(serverId: UUID) -> [LegacyPhoneMCPEntry] {
        guard let file = rawFile(serverId: serverId) else { return [] }
        return file.servers.compactMap(entry)
    }

    /// Removes one entry: its Keychain values first, then the entry. If a value cannot be deleted the entry stays
    /// listed, so the delete can be tried again and no value is left that nothing points to.
    static func remove(_ entryId: UUID, serverId: UUID,
                       deletingValue: (UUID) throws -> Void = deleteValue) throws {
        guard let file = rawFile(serverId: serverId) else { return }
        if let gone = file.servers.first(where: { ($0["id"] as? String) == entryId.uuidString }).flatMap(entry) {
            try deleteValues(gone, with: deletingValue)
        }
        let kept = file.servers.filter { ($0["id"] as? String) != entryId.uuidString }
        try write(kept, root: file.root, serverId: serverId)
    }

    /// Removes every entry, its Keychain values and the file.
    static func removeAll(serverId: UUID) throws {
        if let file = rawFile(serverId: serverId) {
            for raw in file.servers {
                if let entry = entry(raw) { try deleteValues(entry, with: deleteValue) }
            }
        }
        let url = fileURL(serverId: serverId)
        if FileManager.default.fileExists(atPath: url.path) {
            try FileManager.default.removeItem(at: url)
        }
    }

    /// Called when a gateway server is deleted, so no Keychain item outlives it.
    static func deleteStoredData(serverId: UUID) throws {
        try removeAll(serverId: serverId)
    }

    // MARK: Private

    private static func rawFile(serverId: UUID) -> (root: [String: Any], servers: [[String: Any]])? {
        let url = fileURL(serverId: serverId)
        guard let data = try? Data(contentsOf: url),
              let root = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let servers = root["servers"] as? [[String: Any]] else { return nil }
        return (root, servers)
    }

    private static func entry(_ raw: [String: Any]) -> LegacyPhoneMCPEntry? {
        guard let id = (raw["id"] as? String).flatMap(UUID.init(uuidString:)),
              let name = raw["name"] as? String else { return nil }
        return LegacyPhoneMCPEntry(
            id: id,
            name: name,
            isHTTP: (raw["transport"] as? String) == "http",
            url: raw["url"] as? String,
            command: raw["command"] as? String,
            args: raw["args"] as? [String] ?? [],
            headerNames: raw["headerNames"] as? [String] ?? [],
            envNames: raw["envNames"] as? [String] ?? [],
            isEnabled: raw["isEnabled"] as? Bool ?? true
        )
    }

    private static func write(_ servers: [[String: Any]], root: [String: Any], serverId: UUID) throws {
        let url = fileURL(serverId: serverId)
        if servers.isEmpty {
            if FileManager.default.fileExists(atPath: url.path) { try FileManager.default.removeItem(at: url) }
            return
        }
        var out = root
        out["servers"] = servers
        let data = try JSONSerialization.data(withJSONObject: out, options: [.prettyPrinted, .sortedKeys])
        try data.write(to: url, options: [.atomic, .completeFileProtection])
    }

    private static func deleteValues(_ entry: LegacyPhoneMCPEntry, with delete: (UUID) throws -> Void) throws {
        for name in entry.headerNames {
            try delete(LegacyPhoneMCPValues.itemId(entryId: entry.id, kind: "header", name: name))
        }
        for name in entry.envNames {
            try delete(LegacyPhoneMCPValues.itemId(entryId: entry.id, kind: "env", name: name))
        }
    }

    static func deleteValue(_ itemId: UUID) throws {
        try KeychainStore(service: LegacyPhoneMCPValues.service).delete(serverId: itemId, field: .token)
    }
}

/// The Keychain items the old list wrote, found by the same ids they were saved under.
enum LegacyPhoneMCPValues {
    static let service = "com.acpcode.mcp-values"

    /// A stable UUID for one value: the first 16 bytes of SHA-256 over the entry id, kind and name.
    static func itemId(entryId: UUID, kind: String, name: String) -> UUID {
        let digest = Array(SHA256.hash(data: Data("\(entryId.uuidString)|\(kind)|\(name)".utf8)))
        return UUID(uuid: (
            digest[0], digest[1], digest[2], digest[3], digest[4], digest[5], digest[6], digest[7],
            digest[8], digest[9], digest[10], digest[11], digest[12], digest[13], digest[14], digest[15]
        ))
    }
}

/// Moving an old entry to the gateway (simplify 4.2). Only names carry over: the values are typed again, so no secret
/// is copied by the move.
enum GatewayMCPPhoneMove {
    /// True when the gateway already has this web address, so a move would give the server twice. A program is never
    /// matched: the gateway does not show its command.
    static func isOnGateway(_ entry: LegacyPhoneMCPEntry, servers: [GatewayMCPServer]) -> Bool {
        guard entry.isHTTP, let url = entry.url.flatMap(address) else { return false }
        return servers.contains { $0.transport == "http" && $0.url.flatMap(address) == url }
    }

    /// The address without the differences that do not matter: case of the scheme and host, and a last slash.
    private static func address(_ text: String) -> String? {
        guard var parts = URLComponents(string: text.trimmingCharacters(in: .whitespaces)) else { return nil }
        parts.scheme = parts.scheme?.lowercased()
        parts.host = parts.host?.lowercased()
        if parts.path.hasSuffix("/") { parts.path.removeLast() }
        return parts.string
    }

    static func draft(from entry: LegacyPhoneMCPEntry) -> GatewayMCPEntryDraft {
        GatewayMCPEntryDraft(
            name: entry.name,
            transport: entry.isHTTP ? "http" : "stdio",
            url: entry.isHTTP ? entry.url : nil,
            command: entry.isHTTP ? nil : entry.command,
            args: entry.isHTTP ? nil : entry.args,
            headers: entry.isHTTP ? entry.headerNames.map { GatewayMCPPair(name: $0, value: nil) } : [],
            env: entry.isHTTP ? [] : entry.envNames.map { GatewayMCPPair(name: $0, value: nil) },
            defaultEnabled: entry.isEnabled,
            allowedDomains: [],
            signInHelp: nil
        )
    }
}
