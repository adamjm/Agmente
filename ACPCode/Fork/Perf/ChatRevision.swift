import Foundation

/// Process-wide source of chat revisions (docs/design/text-performance-plan.md, P2.2).
///
/// A revision is a number that changes on every write to a session's `chatMessages`. The values are unique across
/// all view models, so a transcript view that is handed a different session's view model never sees two equal
/// revisions and so never skips a render by mistake. Safe to call from any thread.
enum ChatRevision {
    private static let lock = NSLock()
    private static var last: UInt64 = 0

    static func next() -> UInt64 {
        lock.lock()
        defer { lock.unlock() }
        last &+= 1
        return last
    }
}

/// Decides whether `ChatTranscriptContainerView.updateUIView` must render again (P2.2).
///
/// With a revision the decision is one integer compare and does not read the messages. Without one (the debug
/// gallery builds transcripts from plain arrays) it falls back to the old whole-array compare.
enum ChatTranscriptRenderDecision {
    static func shouldRender(
        hasRendered: Bool,
        revision: UInt64?,
        lastRevision: UInt64?,
        messages: @autoclosure () -> [ChatMessage],
        lastMessages: @autoclosure () -> [ChatMessage]
    ) -> Bool {
        guard hasRendered else { return true }
        if let revision {
            return revision != lastRevision
        }
        return lastMessages() != messages()
    }
}
