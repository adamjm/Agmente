import Foundation

/// Per-message memo for `ChatEntryMapper` (docs/design/text-performance-plan.md, P2.3).
///
/// ## Why this cannot miss a change
/// An item stores the whole `ChatMessage` that was mapped, and a lookup counts as a hit only when the stored message
/// `==` the message being mapped. `ChatMessage ==` is the synthesized one: it compares id, role, content, isStreaming,
/// segments (id, kind, text, every `ToolCallDisplay` field, media), images and isError. Those are all the inputs of the
/// mapper, and the mapper is a pure function of them, so an equal message maps to equal entries. There is no revision
/// to forget to bump. Two inputs compare by identity: `ForkMediaItem` and `ChatImageData` are equal when their ids are
/// equal, and both hold their payload in `let` properties, so the same id always means the same payload.
///
/// ## Cost
/// An unchanged message shares its string and array buffers with the stored copy, and Swift's `String ==` and
/// `Array ==` return at once on shared storage, so a hit costs a few pointer compares. A message that was rebuilt with
/// equal but unshared storage costs one full compare, and the cache then holds the new copy so the next compare is fast.
/// A changed message misses and is mapped again, which is the O(changed message) work a streamed chunk needs.
///
/// ## Threads and size
/// `render` maps on a background queue. The lock guards only the dictionary swap, never the mapping, and each call
/// stores a dictionary holding just the messages it saw, so the cache never grows beyond the transcript.
final class ChatEntryMappingCache: @unchecked Sendable {
    /// The rows one content segment produced, kept with the segment they came from.
    struct SegmentItem {
        let segment: AssistantSegment
        let isStreaming: Bool
        let entries: [ChatEntry]
    }

    struct Item {
        let message: ChatMessage
        let entries: [ChatEntry]
        /// Rows of each content segment of `message`, by segment id. Empty for a message with no `segments`.
        var segments: [UUID: SegmentItem] = [:]
    }

    private let lock = NSLock()
    private var items: [UUID: Item] = [:]
    private var segmentMappings = 0

    func snapshot() -> [UUID: Item] {
        lock.lock()
        defer { lock.unlock() }
        return items
    }

    func replace(with newItems: [UUID: Item]) {
        lock.lock()
        items = newItems
        lock.unlock()
    }

    var count: Int {
        lock.lock()
        defer { lock.unlock() }
        return items.count
    }

    /// Number of content segments the mapper has mapped (not reused). Tests read it to see that only changed segments
    /// were mapped.
    func recordSegmentMapping() {
        lock.lock()
        segmentMappings += 1
        lock.unlock()
    }

    var segmentMappingCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return segmentMappings
    }
}
