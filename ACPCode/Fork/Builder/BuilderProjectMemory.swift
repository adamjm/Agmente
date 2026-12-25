import Foundation

/// The builder's own project id on each server (plan 27.2, fix 5). The import bar shows only in that project, not in
/// any project with the same name. The id is kept between launches, because the gateway lists agent folders without it.
enum BuilderProjectMemory {
    static func key(_ serverId: UUID) -> String { "acpcode.builder.projectId.\(serverId.uuidString)" }

    static func remember(projectId: String, serverId: UUID, defaults: UserDefaults = .standard) {
        defaults.set(projectId, forKey: key(serverId))
    }

    /// The builder project of this server, or nil until a folder has been prepared on it.
    static func projectId(serverId: UUID, defaults: UserDefaults = .standard) -> String? {
        guard let id = defaults.string(forKey: key(serverId)), !id.isEmpty else { return nil }
        return id
    }
}
