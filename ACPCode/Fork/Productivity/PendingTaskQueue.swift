import Combine
import Foundation

// Tasks added while the Mac cannot be reached (docs/design/productivity-area-plan.md 6.4).
// Each item has a client id; the gateway treats a repeated id as the same task, so a resend after a lost answer
// does not add a second one.

/// A task the phone holds until the gateway takes it.
struct PendingTask: Codable, Equatable, Identifiable {
    var id: UUID
    var title: String
    var queuedAt: Date
    /// Set when the gateway refused the task. The item stays until the person removes it; it is not sent again.
    var refusal: String?
}

/// Whether an error means the gateway could not be reached, so the work should wait. A refusal of the request
/// is a `ProductivityError` other than `.offline`. Any other error may have reached the gateway, so it is
/// treated as "cannot confirm" and waits too.
func productivityIsConnectionError(_ error: Error) -> Bool {
    guard let productivity = error as? ProductivityError else { return true }
    return productivity == .offline
}

/// Whether sending the same request again, with the same client id, is safe and may succeed later. True when the
/// gateway did not make the call (offline, server offline, not sent, in progress) or the outcome is unknown
/// (an answer that cannot be read, or any error that is not a refusal). The gateway treats a repeated id as one task,
/// so a retry cannot add a second one. False for a final refusal: the same text then needs a new id.
func productivityCanRetrySameId(_ error: Error) -> Bool {
    guard let productivity = error as? ProductivityError else { return true }
    switch productivity {
    case .offline, .serverUnreachable, .notSent, .inProgress, .unconfirmed: return true
    default: return false
    }
}

@MainActor
final class PendingTaskQueue: ObservableObject {
    struct FlushOutcome: Equatable {
        var sent = 0
        var refused = 0
        /// True when the gateway could not be reached and the flush stopped there.
        var offline = false
        /// True when the pass stopped at an item that may be sent later (server offline, not sent, or in progress).
        /// The items from that one on stay queued, in order, and wait for the next pass.
        var waiting = false
    }

    @Published private(set) var items: [PendingTask]
    private let fileURL: URL?
    private let now: () -> Date
    /// The file is there but could not be read (the phone was locked). It is not overwritten until it has been read.
    private var unread = false
    /// The pass that is running, so two callers never send the same item twice.
    private var inFlight: Task<FlushOutcome, Never>?

    /// `fileURL` nil keeps the queue in memory only (tests, previews).
    init(fileURL: URL? = nil, now: @escaping () -> Date = { Date() }) {
        self.fileURL = fileURL
        self.now = now
        let stored = Self.load(from: fileURL)
        items = stored ?? []
        unread = stored == nil
    }

    /// Adds a task. Returns nil when the title is empty after trimming.
    @discardableResult
    func enqueue(title: String, clientId: UUID = UUID()) -> PendingTask? {
        let text = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return nil }
        let item = PendingTask(id: clientId, title: text, queuedAt: now(), refusal: nil)
        items.append(item)
        persist()
        return item
    }

    func remove(id: UUID) {
        items.removeAll { $0.id == id }
        persist()
    }

    /// Holds every task that was waiting to be sent, with the reason on each. A held task is never sent; the person
    /// removes it. A task that already has a reason keeps it.
    func hold(reason: String) {
        reloadIfUnread()
        guard items.contains(where: { $0.refusal == nil }) else { return }
        for index in items.indices where items[index].refusal == nil {
            items[index].refusal = reason
        }
        persist()
    }

    /// Sends each item that has no refusal yet, once, in order. A connection error stops the pass and keeps the rest.
    /// A refusal keeps its item with the reason. A call made while a pass runs waits for that pass.
    func flush(_ service: any ProductivityService) async -> FlushOutcome {
        if let inFlight { return await inFlight.value }
        let pass = Task { await self.send(service) }
        inFlight = pass
        let outcome = await pass.value
        inFlight = nil
        return outcome
    }

    private func send(_ service: any ProductivityService) async -> FlushOutcome {
        var outcome = FlushOutcome()
        let ids = items.filter { $0.refusal == nil }.map(\.id)
        for id in ids {
            // Read again: an item held while an earlier one was on its way is not sent.
            guard let item = items.first(where: { $0.id == id }), item.refusal == nil else { continue }
            do {
                _ = try await service.addTask(title: item.title, clientId: item.id)
                items.removeAll { $0.id == id }
                outcome.sent += 1
                persist()
            } catch {
                if productivityIsConnectionError(error) {
                    outcome.offline = true
                    break
                }
                // The item may still be sent later. Stop here so the items behind it keep their order.
                // An unreadable answer is not waited for: the gateway gives the same answer to the same id, so it
                // would hold back the items behind it for good, and after the gateway forgets the id a resend
                // could add the task twice. It is marked instead, and the person checks their tasks.
                if productivityCanRetrySameId(error), error as? ProductivityError != .unconfirmed {
                    outcome.waiting = true
                    break
                }
                let reason = (error as? ProductivityError)?.message ?? "Not sent."
                if let index = items.firstIndex(where: { $0.id == id }) {
                    items[index].refusal = reason
                }
                outcome.refused += 1
                persist()
            }
        }
        return outcome
    }

    private func persist() {
        guard let fileURL else { return }
        reloadIfUnread()
        guard !unread else { return }
        guard let data = try? JSONEncoder().encode(items) else { return }
        try? ProductivityFileStore.write(data, to: fileURL)
    }

    private func reloadIfUnread() {
        guard unread, let stored = Self.load(from: fileURL) else { return }
        items = stored + items.filter { item in !stored.contains { $0.id == item.id } }
        unread = false
    }

    /// Nil when the file exists but cannot be read now.
    private static func load(from fileURL: URL?) -> [PendingTask]? {
        guard let fileURL, FileManager.default.fileExists(atPath: fileURL.path) else { return [] }
        guard let data = try? Data(contentsOf: fileURL) else { return nil }
        return (try? JSONDecoder().decode([PendingTask].self, from: data)) ?? []
    }
}

/// One queue per server file, shared by every screen of that server. Two instances on one file would each write
/// their own items and overwrite the other's.
@MainActor
enum PendingTaskQueues {
    private static var queues: [URL: PendingTaskQueue] = [:]

    /// The queue of a file, made on first use. Nil makes a queue that is kept in memory only.
    static func shared(for fileURL: URL?, now: @escaping () -> Date = { Date() }) -> PendingTaskQueue {
        guard let fileURL else { return PendingTaskQueue(now: now) }
        if let existing = queues[fileURL] { return existing }
        let queue = PendingTaskQueue(fileURL: fileURL, now: now)
        queues[fileURL] = queue
        return queue
    }

    /// Drops the queue of a removed server, so a later write cannot bring its file back.
    static func forget(fileURL: URL) {
        queues[fileURL] = nil
    }
}
