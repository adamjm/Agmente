import Foundation

/// Coalesces chat writes to local storage (docs/design/text-performance-plan.md, P1.1).
///
/// Writing the whole history to Core Data for every streamed chunk costs O(history) per token on the main thread.
/// This scheduler turns a burst of requests for one session into one write. It is a throttle, not a debounce: the
/// first request starts a timer and later requests join it, so a stream that never pauses still writes every
/// `interval` seconds and the data on disk is at most that stale.
@MainActor
final class ChatPersistenceScheduler {
    struct Key: Hashable {
        let serverId: UUID
        let sessionId: String
    }

    /// Seconds between writes for a session that is streaming.
    static let defaultInterval: TimeInterval = 1.5

    private let interval: TimeInterval
    private let write: (UUID, String) -> Void
    private var timers: [Key: Task<Void, Never>] = [:]

    /// The number of writes done so far. Tests read it.
    private(set) var writeCount = 0

    init(interval: TimeInterval = ChatPersistenceScheduler.defaultInterval, write: @escaping (UUID, String) -> Void) {
        self.interval = interval
        self.write = write
    }

    var pendingCount: Int { timers.count }

    func hasPending(serverId: UUID, sessionId: String) -> Bool {
        timers[Key(serverId: serverId, sessionId: sessionId)] != nil
    }

    /// Asks for a write. `immediate` writes now (nothing is streaming, so this is a turn boundary or a user action);
    /// otherwise the write happens when the session's timer fires.
    func request(serverId: UUID, sessionId: String, immediate: Bool) {
        let key = Key(serverId: serverId, sessionId: sessionId)
        if immediate {
            cancelTimer(for: key)
            perform(key)
            return
        }
        guard timers[key] == nil else { return } // already scheduled: the write will see the latest state
        let interval = self.interval
        timers[key] = Task { [weak self] in
            try? await Task.sleep(nanoseconds: UInt64(interval * 1_000_000_000))
            guard !Task.isCancelled else { return }
            self?.timerFired(key)
        }
    }

    /// Writes now if a write is pending for the session. Call before anything reads the session from storage.
    func flush(serverId: UUID, sessionId: String) {
        let key = Key(serverId: serverId, sessionId: sessionId)
        guard timers[key] != nil else { return }
        cancelTimer(for: key)
        perform(key)
    }

    /// Writes every pending session now. Call when the app leaves the foreground.
    func flushAll() {
        for key in Array(timers.keys) {
            cancelTimer(for: key)
            perform(key)
        }
    }

    /// Drops a pending write without doing it. Call when the session's data is removed.
    func cancel(serverId: UUID, sessionId: String) {
        cancelTimer(for: Key(serverId: serverId, sessionId: sessionId))
    }

    /// Drops every pending write of a server.
    func cancelAll(serverId: UUID) {
        for key in Array(timers.keys) where key.serverId == serverId {
            cancelTimer(for: key)
        }
    }

    private func timerFired(_ key: Key) {
        guard timers[key] != nil else { return }
        timers[key] = nil
        perform(key)
    }

    private func cancelTimer(for key: Key) {
        timers[key]?.cancel()
        timers[key] = nil
    }

    private func perform(_ key: Key) {
        writeCount += 1
        write(key.serverId, key.sessionId)
    }
}
