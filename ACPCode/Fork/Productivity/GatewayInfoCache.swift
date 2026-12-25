import Foundation
import ACPClient

// The gateway's identity from its last live `initialize`, one file per server (FR-65, PLAN 13.8).
// It lets the Productivity tab and the offline copy show after a cold launch with no connection.
// It holds no secret: only the version, the extension names and the runner ids and names.
// Stored with complete protection and excluded from backup, like `ProductivityCache`. A copy older than
// `ProductivityCache.maxAge` is not returned. A live answer always replaces it; a removed server loses it.

/// The stored form of `GatewayInfo`. The app's model is not Codable, so the file holds this mirror.
struct GatewayInfoRecord: Codable, Equatable {
    struct Runner: Codable, Equatable {
        var id: String
        var name: String
        /// Optional so a copy saved before these existed still loads (D-167, D-164).
        var isolation: String?
        var productivity: Bool?
        var mcpProxy: Bool?
    }

    var savedAt: Date
    var version: String
    var extensions: [String]
    var runners: [Runner]
    var defaultRunner: String?
    /// "on", "off" or "unknown" (28.3). Optional, so a copy saved before it existed still loads; the extensions
    /// then decide, as they did before.
    var productivityState: String?

    init(savedAt: Date, info: GatewayInfo) {
        self.savedAt = savedAt
        version = info.version
        extensions = info.extensions
        runners = info.runners.map { Runner(id: $0.id, name: $0.name, isolation: $0.isolation, productivity: $0.productivity, mcpProxy: $0.mcpProxy) }
        defaultRunner = info.defaultRunner
        productivityState = info.productivityState.rawValue
    }

    var info: GatewayInfo {
        GatewayInfo(version: version, extensions: extensions,
                    runners: runners.map { GatewayRunner(id: $0.id, name: $0.name, isolation: $0.isolation, productivity: $0.productivity == true, mcpProxy: $0.mcpProxy == true) },
                    defaultRunner: defaultRunner,
                    productivityState: productivityState.flatMap { GatewayProductivityState(rawValue: $0) })
    }
}

/// Reads and writes the gateway copy of each server. Not main-actor bound: it does file I/O only.
final class GatewayInfoCache {
    /// The folder the copies are in. The productivity copy of a server is beside it.
    let directory: URL
    private let fileManager: FileManager
    private let now: () -> Date

    init(directory: URL, fileManager: FileManager = .default, now: @escaping () -> Date = { Date() }) {
        self.directory = directory
        self.fileManager = fileManager
        self.now = now
    }

    /// The app's cache folder: the same one as the productivity copy.
    static func defaultCache() -> GatewayInfoCache {
        GatewayInfoCache(directory: ProductivityCache.defaultDirectory())
    }

    /// The file of one server. The server id is checked by `ProductivityCache`, so the rule is the same.
    func fileURL(serverId: String) throws -> URL {
        let base = try ProductivityCache(directory: directory).fileURL(serverId: serverId)
        return base.deletingPathExtension().appendingPathExtension("gateway.json")
    }

    /// Writes the copy of a live answer. A refused server id or a removed server throws, and nothing is written.
    func save(_ info: GatewayInfo, serverId: String) throws {
        let url = try fileURL(serverId: serverId)
        let data = try JSONEncoder().encode(GatewayInfoRecord(savedAt: now(), info: info))
        try ProductivityFileStore.write(data, to: url, fileManager: fileManager)
    }

    /// The copy, or nil when there is none, it cannot be read, or it is older than the maximum age.
    /// A file that does not decode or is too old is deleted.
    func load(serverId: String) -> GatewayInfo? {
        guard let url = try? fileURL(serverId: serverId), fileManager.fileExists(atPath: url.path) else { return nil }
        guard let data = try? Data(contentsOf: url) else { return nil }
        guard let record = try? JSONDecoder().decode(GatewayInfoRecord.self, from: data) else {
            try? fileManager.removeItem(at: url)
            return nil
        }
        if now().timeIntervalSince(record.savedAt) > ProductivityCache.maxAge {
            try? fileManager.removeItem(at: url)
            return nil
        }
        return record.info
    }

    /// Removes the copy of a server that is no longer a gateway. The server can still be saved to later.
    func remove(serverId: String) {
        guard let url = try? fileURL(serverId: serverId) else { return }
        try? fileManager.removeItem(at: url)
    }

    /// Removes the copy of one server and refuses later saves to it (the same rule as the productivity copy).
    func delete(serverId: String) {
        guard let url = try? fileURL(serverId: serverId) else { return }
        ProductivityFileStore.forbid(url)
        try? fileManager.removeItem(at: url)
    }

    /// Removes a removed server's copy. `ProductivityCache.forgetServer` calls this.
    static func forgetServer(_ id: UUID, directory: URL = ProductivityCache.defaultDirectory()) {
        GatewayInfoCache(directory: directory).delete(serverId: id.uuidString)
    }

    /// The copies of the given servers that exist and are still fresh, keyed by server id.
    static func restore(serverIds: [UUID], cache: GatewayInfoCache) -> [UUID: GatewayInfo] {
        var restored: [UUID: GatewayInfo] = [:]
        for id in serverIds {
            if let info = cache.load(serverId: id.uuidString) { restored[id] = info }
        }
        return restored
    }
}
