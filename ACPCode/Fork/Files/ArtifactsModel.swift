import Foundation
import ACPClient

/// The files a session or a routine run created or changed, grouped by turn, newest first (FR-87, D-166).
@MainActor
final class ArtifactsModel: ObservableObject {
    enum Scope: Equatable {
        case session(String)
        case run(String)
    }

    /// The artifacts of one turn. A nil turn holds files the gateway could not place in a turn.
    struct Group: Identifiable, Equatable {
        let turn: Int?
        let artifacts: [GatewayArtifact]

        var id: String { turn.map(String.init) ?? "none" }
    }

    let scope: Scope
    let source: ProjectFileSource

    @Published private(set) var projectId: String?
    @Published private(set) var groups: [Group] = []
    @Published private(set) var truncated = false
    @Published private(set) var isLoading = false
    @Published private(set) var errorText: String?

    init(scope: Scope, source: ProjectFileSource) {
        self.scope = scope
        self.source = source
    }

    func load() async {
        isLoading = true
        errorText = nil
        defer { isLoading = false }
        do {
            let list: GatewayArtifactList
            switch scope {
            case .session(let id): list = try await source.listArtifacts(sessionId: id, runId: nil)
            case .run(let id): list = try await source.listArtifacts(sessionId: nil, runId: id)
            }
            projectId = list.projectId
            groups = Self.group(list.artifacts)
            truncated = list.truncated ?? false
        } catch {
            groups = []
            errorText = FileRefusalText.text(for: error)
        }
    }

    /// Groups by turn, the latest turn first. Inside a turn, the newest file first, then by path.
    static func group(_ artifacts: [GatewayArtifact]) -> [Group] {
        let byTurn = Dictionary(grouping: artifacts, by: { $0.turn })
        let turns = byTurn.keys.sorted { a, b in
            switch (a, b) {
            case let (x?, y?): return x > y
            case (nil, _): return false
            case (_, nil): return true
            }
        }
        return turns.map { turn in
            let items = (byTurn[turn] ?? []).sorted { a, b in
                let da = a.modifiedDate ?? .distantPast
                let db = b.modifiedDate ?? .distantPast
                if da != db { return da > db }
                return a.path < b.path
            }
            return Group(turn: turn, artifacts: items)
        }
    }
}
