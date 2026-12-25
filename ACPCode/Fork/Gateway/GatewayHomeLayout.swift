import Foundation
import ACPClient

/// One project on the gateway home screen with its sessions (FR-26). Pure data, so the ordering
/// rules are tested without a view.
struct GatewayProjectSection: Identifiable, Equatable {
    /// The project, or nil for sessions whose project the gateway no longer lists.
    let project: GatewayProject?
    let sessions: [GatewaySession]
    /// The newest session activity, computed once when the section is built (D-132). It used to be a computed
    /// property that parsed every session's date on each read.
    let lastActivity: Date?

    init(project: GatewayProject?, sessions: [GatewaySession]) {
        self.init(project: project, sessions: sessions, lastActivity: sessions.compactMap(\.lastActivityDate).max())
    }

    /// For a caller that already holds the sessions' dates.
    init(project: GatewayProject?, sessions: [GatewaySession], lastActivity: Date?) {
        self.project = project
        self.sessions = sessions
        self.lastActivity = lastActivity
    }

    var id: String { project?.id ?? "other" }
    var title: String { project?.name ?? "Other" }
    var unread: Int { sessions.reduce(0) { $0 + $1.unread } }
    var awaitingApproval: Int { sessions.filter { $0.status == .awaitingApproval }.count }
}

enum GatewayHomeLayout {
    /// The counts for the summary card: a session is active while a turn runs or an approval waits,
    /// idle otherwise (an errored session is idle too: nothing is running in it).
    static func counts(_ sessions: [GatewaySession]) -> (active: Int, idle: Int) {
        let active = sessions.filter { $0.status == .running || $0.status == .awaitingApproval }.count
        return (active, sessions.count - active)
    }

    /// Sections newest first by their latest session activity; a project with no sessions comes after
    /// those that have some, by name, so a new session can still be started in it. Inside a section,
    /// sessions are newest first, with the session id as the tie-break so the order never flickers.
    /// Sessions of an unknown project go in a last "Other" section. A search text keeps sessions whose
    /// title or project name contains it, and drops the sections left empty.
    static func sections(projects: [GatewayProject], sessions: [GatewaySession], search: String = "") -> [GatewayProjectSection] {
        let query = search.trimmingCharacters(in: .whitespacesAndNewlines)
        func matches(_ session: GatewaySession, project: GatewayProject?) -> Bool {
            guard !query.isEmpty else { return true }
            return (session.title ?? SessionTitle.untitled).localizedCaseInsensitiveContains(query)
                || (project?.name ?? "Other").localizedCaseInsensitiveContains(query)
        }
        // Each date is read once per call (D-131), and a text is parsed once per process (D-132). `latest` is the
        // newest of the list's dates, handed to the section so it does not read them again.
        func ordered(_ list: [GatewaySession]) -> (sessions: [GatewaySession], latest: Date?) {
            let decorated = list.map { (session: $0, date: $0.lastActivityDate) }
            let sorted = decorated.sorted { lhs, rhs in
                switch (lhs.date, rhs.date) {
                case let (l?, r?) where l != r: return l > r
                case (_?, nil): return true
                case (nil, _?): return false
                default: return lhs.session.sessionId < rhs.session.sessionId
                }
            }
            return (sorted.map(\.session), decorated.compactMap(\.date).max())
        }

        let byProject = Dictionary(grouping: sessions, by: \.projectId)
        var result: [GatewayProjectSection] = []
        for project in projects {
            let kept = ordered((byProject[project.id] ?? []).filter { matches($0, project: project) })
            if kept.sessions.isEmpty && !query.isEmpty { continue }
            result.append(GatewayProjectSection(project: project, sessions: kept.sessions, lastActivity: kept.latest))
        }
        result = result.map { (section: $0, date: $0.lastActivity) }.sorted { lhs, rhs in
            switch (lhs.date, rhs.date) {
            case let (l?, r?) where l != r: return l > r
            case (_?, nil): return true
            case (nil, _?): return false
            default: return lhs.section.title.localizedCaseInsensitiveCompare(rhs.section.title) == .orderedAscending
            }
        }.map(\.section)
        let known = Set(projects.map(\.id))
        let orphans = ordered(sessions.filter { !known.contains($0.projectId) && matches($0, project: nil) })
        if !orphans.sessions.isEmpty {
            result.append(GatewayProjectSection(project: nil, sessions: orphans.sessions, lastActivity: orphans.latest))
        }
        return result
    }
}
