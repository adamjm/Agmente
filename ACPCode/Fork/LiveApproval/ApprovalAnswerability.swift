import Foundation
import ACPClient

/// Whether an approval may be answered from outside the app's own screens (task 12.8, D-142). Outside means
/// the Live Activity, its Once and Deny intents, and any Shortcut that reaches them. The productivity workspace
/// is answered only in the app. The rule fails closed: an approval counts as answerable only when its project
/// is in a list that has loaded, and the project is an ordinary one (no kind, or `code`). An unknown project,
/// a list not yet loaded, or a kind this app does not know all refuse.
enum ApprovalAnswerability {
    static func allowsAnswerControls(projectId: String, projects: [GatewayProject]?) -> Bool {
        guard let project = projects?.first(where: { $0.id == projectId }) else { return false }
        return project.kind == nil || project.kind == "code"
    }
}

/// The project list the rule above is judged with, for the selected gateway only. It reads the home's list, and
/// when that list does not hold the project (not loaded yet, a background launch with no screen, a new project),
/// it asks the gateway itself. A list of one server is never used for another.
@MainActor
final class ApprovalProjects {
    private let serverId: () -> UUID?
    /// The home's list for the selected server, or nil when it is not loaded or belongs to another server.
    private let home: () -> [GatewayProject]?
    private let client: () -> GatewayClient?
    private var fetched: (serverId: UUID, projects: [GatewayProject])?
    /// Projects already asked about, so one the gateway does not list cannot cause a request loop.
    private var requested: Set<String> = []

    init(serverId: @escaping () -> UUID?, home: @escaping () -> [GatewayProject]?, client: @escaping () -> GatewayClient?) {
        self.serverId = serverId
        self.home = home
        self.client = client
    }

    /// Answers from what is already known. Unknown refuses.
    func allows(_ projectId: String) -> Bool {
        ApprovalAnswerability.allowsAnswerControls(projectId: projectId, projects: known())
    }

    /// Asks the gateway for its list when `projectId` is not known. True when a new list arrived.
    func loadIfNeeded(_ projectId: String) async -> Bool {
        guard !contains(projectId), !requested.contains(projectId) else { return false }
        requested.insert(projectId)
        if await load() { return true }
        requested.remove(projectId) // nothing arrived: a later change may try again
        return false
    }

    /// For the answer path: loads the list first when it has to, then judges.
    func allowsLoading(_ projectId: String) async -> Bool {
        if !contains(projectId) { _ = await load() }
        return allows(projectId)
    }

    private func load() async -> Bool {
        guard let server = serverId(), let client = client(),
              let projects = try? await client.projects(),
              serverId() == server else { return false }
        fetched = (server, projects)
        return true
    }

    private func contains(_ projectId: String) -> Bool {
        known()?.contains { $0.id == projectId } == true
    }

    private func known() -> [GatewayProject]? {
        let own = fetched.flatMap { $0.serverId == serverId() ? $0.projects : nil }
        guard let listed = home() else { return own }
        return listed + (own ?? [])
    }
}
