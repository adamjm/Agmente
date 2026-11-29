import Foundation

/// Decides whether a "session had activity" bump can be skipped (docs/design/text-performance-plan.md, P1.4).
///
/// Every streamed chunk used to bump its session: remove and insert in the list, re-sort all sessions, publish the
/// list, and fetch and save in Core Data, all on the main thread. When the session is already first in the list and
/// was bumped a moment ago, none of that changes anything the user can see, so the repeat is skipped. The first bump,
/// a bump of a session that is not first, and a forced bump (the end of a replay) always run.
struct SessionBumpThrottle {
    /// Seconds within which a repeat bump of the session that is already first is skipped. The list shows the
    /// last-activity time of a streaming session at most this much out of date.
    static let defaultInterval: TimeInterval = 3

    struct Key: Hashable {
        let serverId: UUID
        let sessionId: String
    }

    let interval: TimeInterval
    private var lastBump: [Key: Date] = [:]

    /// Bumps that ran and bumps that were skipped. Tests read them.
    private(set) var performedCount = 0
    private(set) var skippedCount = 0

    init(interval: TimeInterval = SessionBumpThrottle.defaultInterval) {
        self.interval = interval
    }

    /// Returns true when the bump must run, and records it. Returns false when it can be skipped.
    mutating func shouldPerform(serverId: UUID, sessionId: String, isFirstInList: Bool, now: Date, force: Bool) -> Bool {
        let key = Key(serverId: serverId, sessionId: sessionId)
        if !force, isFirstInList, let last = lastBump[key] {
            let elapsed = now.timeIntervalSince(last)
            if elapsed >= 0, elapsed < interval {
                skippedCount += 1
                return false
            }
        }
        lastBump[key] = now
        performedCount += 1
        return true
    }
}
