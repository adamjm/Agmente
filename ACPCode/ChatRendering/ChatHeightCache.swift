import Foundation
import CoreGraphics

/// Row heights, keyed by entry, width, content and the content size category.
///
/// Bounded (docs/design/text-performance-plan.md, P3.3). The cap is `defaultCapacity` entries, least recently used
/// out first. One entry is a ~100-byte key and a `CGFloat`, so the cap costs on the order of a megabyte. It is set
/// above the entry count of a long session (the plan's benchmark is about 1,000 messages, which map to a few
/// thousand entries), because a layout pass reads every row once, and a cap below that count would evict the rows
/// before the next pass reads them. Under a live resize each width adds one entry per row, and the cap drops the
/// widths the window no longer has.
///
/// The width stays exact, rounded to a whole point. Bucketing it to 8 pt (ipad-ux-plan section 2.5) was not done:
/// the height of wrapped text depends on the exact width, so a height measured at 400 pt is not the height at
/// 404 pt, and nothing here proves the two agree. Reusing it could clip text or leave a gap.
///
/// The content size category is part of the key, so a Dynamic Type change cannot reuse a height measured at the
/// old size.
final class ChatHeightCache {
    static let defaultCapacity = 8192

    private struct Key: Hashable {
        let entryId: String
        let width: Int
        let contentHash: Int
        let sizeCategory: String

        init(entryId: String, width: CGFloat, contentHash: Int, sizeCategory: String) {
            self.entryId = entryId
            self.width = Int(width.rounded(.toNearestOrAwayFromZero))
            self.contentHash = contentHash
            self.sizeCategory = sizeCategory
        }
    }

    private var cache: LRUCache<Key, CGFloat>
    private let lock = NSLock()

    init(capacity: Int = ChatHeightCache.defaultCapacity) {
        cache = LRUCache(capacity: capacity)
    }

    /// `sizeCategory` is the raw value of the `UIContentSizeCategory` the heights were measured at.
    func height(for entry: ChatEntry, width: CGFloat, sizeCategory: String) -> CGFloat? {
        let key = Key(entryId: entry.id, width: width, contentHash: entry.contentHash, sizeCategory: sizeCategory)
        lock.lock()
        defer { lock.unlock() }
        return cache.value(for: key)
    }

    func store(height: CGFloat, for entry: ChatEntry, width: CGFloat, sizeCategory: String) {
        let key = Key(entryId: entry.id, width: width, contentHash: entry.contentHash, sizeCategory: sizeCategory)
        lock.lock()
        cache.set(height, for: key)
        lock.unlock()
    }

    /// Drops every height of an entry id that is not in `liveIds`.
    func prune(keeping liveIds: Set<String>) {
        lock.lock()
        cache.removeAll(where: { !liveIds.contains($0.entryId) })
        lock.unlock()
    }

    func removeAll() {
        lock.lock()
        cache.removeAll()
        lock.unlock()
    }

    var count: Int {
        lock.lock()
        defer { lock.unlock() }
        return cache.count
    }
}
