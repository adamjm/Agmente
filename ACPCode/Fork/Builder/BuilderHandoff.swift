import Foundation

/// A new agent's first message, with the folder it belongs to and the server it was made on. It is placed in the
/// composer of the next session of that server, once, and never sent.
struct PendingBuilderMessage: Equatable {
    let text: String
    let slug: String
    let serverId: UUID
}

/// Carries a start from the builder to the New Session sheet (plan 25.2). One start opens one sheet: the request is
/// taken by the first scene that asks, and only for the server it was made on. A request older than `lifetime` is dropped.
@MainActor
enum BuilderHandoff {
    static let openSession = Notification.Name("acpcode.builder.openSession")
    /// Posted when the person asks to rehearse an imported agent. The Routines screen takes the id, also when it
    /// is opened for this.
    static let openRoutine = Notification.Name("acpcode.builder.openRoutine")
    static let lifetime: TimeInterval = 600

    struct Request: Equatable {
        let serverId: UUID
        let projectId: String
        let slug: String
        let firstMessage: String
        let made: Date
    }

    private static var pending: Request?
    /// The agent folder of each session started from the builder, by "server/session". Read by the import bar.
    private static var sessionSlugs: [String: String] = [:]

    static func set(serverId: UUID, projectId: String, slug: String, firstMessage: String, now: Date = Date()) {
        pending = Request(serverId: serverId, projectId: projectId, slug: slug, firstMessage: firstMessage, made: now)
    }

    /// Takes the pending request once. Nil when there is none, or it has expired.
    static func takeOpenRequest(now: Date = Date()) -> Request? {
        defer { pending = nil }
        guard let request = pending, now.timeIntervalSince(request.made) <= lifetime else { return nil }
        return request
    }

    static func clear() {
        pending = nil
        pendingRoutine = nil
    }

    private static var pendingRoutine: String?

    static func requestRoutine(_ id: String) {
        pendingRoutine = id
        NotificationCenter.default.post(name: openRoutine, object: nil)
    }

    /// Takes the routine to open, once.
    static func takeRoutine() -> String? {
        defer { pendingRoutine = nil }
        return pendingRoutine
    }

    static func bind(serverId: UUID, sessionId: String, slug: String) {
        sessionSlugs[key(serverId, sessionId)] = slug
    }

    static func slug(serverId: UUID, sessionId: String) -> String? {
        sessionSlugs[key(serverId, sessionId)]
    }

    private static func key(_ serverId: UUID, _ sessionId: String) -> String {
        "\(serverId.uuidString)/\(sessionId)"
    }
}

/// Places a pending builder message in the composer of a new session. It is used only by the server that holds the
/// message, and only once: the message is consumed when it lands, and the text goes in only when the composer is empty.
enum BuilderDraftPrefill {
    /// Returns the consumed message when it belonged to `serverId`, else nil and `pending` is kept.
    @MainActor
    static func place(_ pending: inout PendingBuilderMessage?, serverId: UUID, into draft: ComposerDraft) -> PendingBuilderMessage? {
        guard let message = pending, message.serverId == serverId else { return nil }
        pending = nil
        if draft.text.isEmpty { draft.text = message.text }
        return message
    }
}
