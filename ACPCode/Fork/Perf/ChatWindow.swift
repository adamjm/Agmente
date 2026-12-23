import Foundation

/// Which rows of the chat list are shown (docs/design/long-thread-performance-plan.md, section 3).
///
/// The model, storage, copy, diffs and turn numbers keep the whole transcript. Only the list is cut, and only
/// by this type. It holds the id of the first shown row, not a count, so rows appended below the window never
/// move it. A held id that has left the transcript falls back to the default window.
struct ChatWindow: Equatable {
    /// Rows shown on open and added by each "Show earlier".
    static let pageSize = 200

    /// The id of the first shown row, or nil for the default window (the last `pageSize` rows).
    private(set) var startId: String?

    init(startId: String? = nil) {
        self.startId = startId
    }

    /// The index of the first shown row in `entries`.
    ///
    /// Starts at the held id, else at the default. An open approval before that index is never hidden: the start
    /// moves back to the first such approval.
    func startIndex(in entries: [ChatEntry]) -> Int {
        guard !entries.isEmpty else { return 0 }
        var start = max(0, entries.count - Self.pageSize)
        if let startId, let index = entries.firstIndex(where: { $0.id == startId }) {
            start = index
        }
        if start > 0, let open = entries[..<start].firstIndex(where: Self.isOpenApproval) {
            start = open
        }
        return start
    }

    /// Fixes the window for the current entries.
    ///
    /// While the view is anchored (`anchor` true, not replaying history) the first shown row becomes the held id,
    /// so the window only grows while the view is open. While history is still replaying, no new id is taken, so
    /// the window follows the newest rows. An id already held (an earlier open, or "Show earlier") is kept, so a
    /// reconnect does not take the reader's rows away. An empty transcript resets the window.
    mutating func hold(_ entries: [ChatEntry], anchor: Bool) {
        guard !entries.isEmpty else {
            startId = nil
            return
        }
        guard anchor else { return }
        let start = startIndex(in: entries)
        startId = entries[start...].first { $0.kind != .streamingIndicator }?.id
    }

    /// Moves the window `pageSize` rows earlier, clamped at the top of the transcript.
    mutating func showEarlier(_ entries: [ChatEntry]) {
        guard !entries.isEmpty else {
            startId = nil
            return
        }
        let target = max(0, startIndex(in: entries) - Self.pageSize)
        startId = entries[target].id
    }

    /// A tool call that still waits for an answer. Found by its permission options or approval request id,
    /// not by status, because a later tool update can overwrite the status.
    static func isOpenApproval(_ entry: ChatEntry) -> Bool {
        guard entry.kind == .toolCall, let segment = entry.segment else { return false }
        return FileChangeSummary.hasOpenApproval(segment)
    }
}
