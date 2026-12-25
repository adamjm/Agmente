import Foundation
import ACPClient

/// The builder's list and start (plan 25.2). It holds no secret and changes nothing on the gateway except
/// `builder/prepare`, which makes the agent folder.
@MainActor
final class BuilderModel: ObservableObject {
    @Published private(set) var folders: [GatewayAgentFolder] = []
    @Published private(set) var loadMessage: String?
    @Published private(set) var isPreparing = false
    @Published private(set) var startMessage: String?

    private let service: BuilderService
    private let serverId: UUID

    init(service: BuilderService, serverId: UUID) {
        self.service = service
        self.serverId = serverId
    }

    /// The goal is one plain sentence or paragraph. Blank text is not sent.
    static func canStart(goal: String) -> Bool {
        !goal.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    func load() async {
        do {
            folders = try await service.list()
            loadMessage = nil
        } catch {
            loadMessage = BuilderErrorText.message(for: error)
        }
    }

    /// Makes the agent folder and records its first message in `BuilderHandoff`. Returns the prepared folder, or
    /// nil with `startMessage` set. The session itself is started by the New Session sheet.
    @discardableResult
    func prepare(goal: String, name: String? = nil, routineId: String? = nil) async -> GatewayAgentPrepared? {
        guard Self.canStart(goal: goal), !isPreparing else { return nil }
        isPreparing = true
        startMessage = nil
        defer { isPreparing = false }
        do {
            let prepared = try await service.prepare(goal: goal, name: name, routineId: routineId)
            BuilderHandoff.set(serverId: serverId, projectId: prepared.projectId, slug: prepared.slug, firstMessage: prepared.prompt)
            BuilderProjectMemory.remember(projectId: prepared.projectId, serverId: serverId)
            return prepared
        } catch {
            startMessage = BuilderErrorText.message(for: error)
            return nil
        }
    }

    /// The Agents-project row for a folder, if the list has it.
    func folder(slug: String) -> GatewayAgentFolder? {
        folders.first { $0.slug == slug }
    }
}
