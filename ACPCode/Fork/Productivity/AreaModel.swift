import Foundation
import ACPClient

/// The two halves of the app (D-152). The app opens in Code.
enum AppArea: String, CaseIterable {
    case code
    case productivity

    var title: String { self == .code ? "Code" : "Productivity" }
    var glyph: String { self == .code ? "chevron.left.forwardslash.chevron.right" : "sun.max" }
}

/// A screen of the productivity area, shown in the main area.
enum ProductivityPage: Hashable {
    case today
    case upcoming
    case tasks
    case approvals
    case routines
    case tools
    case newSession
}

/// Which gateway items belong to which area. The workspace project is the only productivity project (D-138).
/// Anything whose project is not known counts as code, so nothing is ever hidden from both areas.
enum AreaRules {
    static func workspaceIds(_ projects: [GatewayProject]) -> Set<String> {
        Set(projects.filter(\.isProductivityWorkspace).map(\.id))
    }

    /// Beside the iPad column, switching area also changes the main area: a productivity page belongs to the
    /// productivity area only. A page already showing (one a link or a push just opened) stays.
    static func clearsMainArea(switchingTo area: AppArea, showing page: ProductivityPage?) -> Bool {
        area == .productivity ? page == nil : page != nil
    }

    static func codeProjects(_ projects: [GatewayProject]) -> [GatewayProject] {
        projects.filter { !$0.isProductivityWorkspace }
    }

    static func codeApprovalCount(_ approvalProjectIds: [String], workspace: Set<String>) -> Int {
        approvalProjectIds.filter { !workspace.contains($0) }.count
    }

    static func workspaceApprovalCount(_ approvalProjectIds: [String], workspace: Set<String>) -> Int {
        approvalProjectIds.filter { workspace.contains($0) }.count
    }

    /// The newest workspace sessions, for the sidebar's Recent list.
    static func recentSessions(_ sessions: [GatewaySession], workspace: Set<String>, limit: Int = 8) -> [GatewaySession] {
        Array(sessions.filter { workspace.contains($0.projectId) }
            .sorted { $0.lastActivity > $1.lastActivity }
            .prefix(limit))
    }
}

/// The counts the drawer shows for the productivity area. A count is nil while it is not known, and is then not shown.
@MainActor
final class ProductivityAreaModel: ObservableObject {
    @Published var area: AppArea = .code
    @Published private(set) var pendingProposals: Int?
    @Published private(set) var failedRoutines: Int?

    func refresh(service: (any ProductivityService)?) async {
        guard let service else {
            reset()
            return
        }
        pendingProposals = try? await service.pendingProposals().count
        failedRoutines = (try? await service.routines())?.filter { $0.lastRuns.last == .failed }.count
    }

    /// Another server, or none: forget what the last one had.
    func reset() {
        area = .code
        pendingProposals = nil
        failedRoutines = nil
    }
}
