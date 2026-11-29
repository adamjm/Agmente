import Foundation
import CoreGraphics
import Testing
import MarkdownView
@testable import ACPCode

/// Text-performance-plan P3.3: the caps, the eviction order, pruning and the size-category key.
struct ChatCacheBoundsTests {
    private func entry(_ text: String = "hello") -> ChatEntry {
        ChatEntry.assistantMarkdown(messageId: UUID(), segmentId: UUID(), text: text)
    }

    // MARK: LRU

    @Test func lruEvictsTheLeastRecentlyUsedFirst() {
        var cache = LRUCache<String, Int>(capacity: 3)
        cache.set(1, for: "a")
        cache.set(2, for: "b")
        cache.set(3, for: "c")
        _ = cache.value(for: "a") // a is now the most recent; b is the oldest
        cache.set(4, for: "d")

        #expect(cache.count == 3)
        #expect(cache.contains("b") == false)
        #expect(cache.keysLeastToMostRecent == ["c", "a", "d"])
    }

    @Test func lruOverwriteDoesNotGrowAndCountsAsUse() {
        var cache = LRUCache<String, Int>(capacity: 2)
        cache.set(1, for: "a")
        cache.set(2, for: "b")
        cache.set(10, for: "a")
        cache.set(3, for: "c")

        #expect(cache.count == 2)
        #expect(cache.contains("b") == false)
        #expect(cache.value(for: "a") == 10)
    }

    @Test func lruRecencyLogStaysBoundedUnderHeavyReads() {
        var cache = LRUCache<Int, Int>(capacity: 100)
        for key in 0..<100 { cache.set(key, for: key) }
        for round in 0..<20_000 { _ = cache.value(for: round % 100) }
        #expect(cache.count == 100)
        #expect(cache.recordCount <= 100 * 3 + 130)
    }

    // MARK: Height cache

    @Test func heightCacheCapHoldsUnderAResizeLoop() {
        let cache = ChatHeightCache(capacity: 200)
        let entries = (0..<50).map { _ in entry() }
        // A drag-resize from 320 to 1,100 pt in 1 pt steps measures every row at every width.
        for width in 320...1_100 {
            for item in entries {
                cache.store(height: CGFloat(width), for: item, width: CGFloat(width), sizeCategory: "L")
            }
            #expect(cache.count <= 200)
        }
        #expect(cache.count == 200)
        // The newest widths survive and the oldest are gone.
        #expect(cache.height(for: entries[0], width: 1_100, sizeCategory: "L") == 1_100)
        #expect(cache.height(for: entries[0], width: 320, sizeCategory: "L") == nil)
    }

    @Test func heightCacheEvictsLeastRecentlyUsed() {
        let cache = ChatHeightCache(capacity: 3)
        let a = entry("a"), b = entry("b"), c = entry("c"), d = entry("d")
        cache.store(height: 1, for: a, width: 300, sizeCategory: "L")
        cache.store(height: 2, for: b, width: 300, sizeCategory: "L")
        cache.store(height: 3, for: c, width: 300, sizeCategory: "L")
        #expect(cache.height(for: a, width: 300, sizeCategory: "L") == 1) // a is recent again
        cache.store(height: 4, for: d, width: 300, sizeCategory: "L")

        #expect(cache.height(for: b, width: 300, sizeCategory: "L") == nil)
        #expect(cache.height(for: a, width: 300, sizeCategory: "L") == 1)
        #expect(cache.height(for: c, width: 300, sizeCategory: "L") == 3)
        #expect(cache.height(for: d, width: 300, sizeCategory: "L") == 4)
    }

    @Test func heightCacheMissesAfterASizeCategoryChange() {
        let cache = ChatHeightCache()
        let item = entry()
        cache.store(height: 80, for: item, width: 390, sizeCategory: "UICTContentSizeCategoryL")

        #expect(cache.height(for: item, width: 390, sizeCategory: "UICTContentSizeCategoryL") == 80)
        #expect(cache.height(for: item, width: 390, sizeCategory: "UICTContentSizeCategoryXXXL") == nil)
        // Going back to the first size hits again: the old height is still right for that size.
        #expect(cache.height(for: item, width: 390, sizeCategory: "UICTContentSizeCategoryL") == 80)
    }

    @Test func heightCacheKeepsTheExactWidth() {
        let cache = ChatHeightCache()
        let item = entry()
        cache.store(height: 80, for: item, width: 400, sizeCategory: "L")
        // No 8 pt bucketing: a width 4 pt away is a different key, because wrapped text can differ.
        #expect(cache.height(for: item, width: 404, sizeCategory: "L") == nil)
        #expect(cache.height(for: item, width: 400.4, sizeCategory: "L") == 80) // rounds to the same whole point
    }

    @Test func heightCachePrunesIdsThatLeftTheTranscript() {
        let cache = ChatHeightCache()
        let keep = entry("keep"), gone = entry("gone")
        for width in [320, 400, 500] as [CGFloat] {
            cache.store(height: 1, for: keep, width: width, sizeCategory: "L")
            cache.store(height: 2, for: gone, width: width, sizeCategory: "L")
        }
        cache.prune(keeping: [keep.id])

        #expect(cache.count == 3)
        #expect(cache.height(for: gone, width: 400, sizeCategory: "L") == nil)
        #expect(cache.height(for: keep, width: 400, sizeCategory: "L") == 1)
    }

    // MARK: Markdown package cache

    @Test func packageCacheCapHoldsAndEvictsOldestFirst() {
        let cache = ChatMarkdownPackageCache(capacity: 4)
        let entries = (0..<10).map { entry("text \($0)") }
        for item in entries {
            _ = cache.package(for: item, theme: .default, themeVersion: 0)
            #expect(cache.count <= 4)
        }
        #expect(cache.count == 4)
        #expect(cache.contains(entryId: entries[0].id) == false)
        #expect(cache.contains(entryId: entries[9].id))
        #expect(cache.contains(entryId: entries[6].id))
        #expect(cache.contains(entryId: entries[5].id) == false)
    }

    @Test func packageCacheReadRefreshesRecency() {
        let cache = ChatMarkdownPackageCache(capacity: 2)
        let a = entry("a"), b = entry("b"), c = entry("c")
        _ = cache.package(for: a, theme: .default, themeVersion: 0)
        _ = cache.package(for: b, theme: .default, themeVersion: 0)
        _ = cache.package(for: a, theme: .default, themeVersion: 0) // a is recent; b is the oldest
        _ = cache.package(for: c, theme: .default, themeVersion: 0)

        #expect(cache.contains(entryId: a.id))
        #expect(cache.contains(entryId: b.id) == false)
        #expect(cache.contains(entryId: c.id))
    }

    @Test func packageCachePrunesIdsThatLeftTheTranscript() {
        let cache = ChatMarkdownPackageCache()
        let keep = entry("keep"), gone = entry("gone")
        _ = cache.package(for: keep, theme: .default, themeVersion: 0)
        _ = cache.package(for: gone, theme: .default, themeVersion: 0)
        cache.prune(keeping: [keep.id])

        #expect(cache.contains(entryId: keep.id))
        #expect(cache.contains(entryId: gone.id) == false)
        #expect(cache.count == 1)
    }

    @Test func packageCacheIsSafeFromTwoThreads() async {
        let cache = ChatMarkdownPackageCache(capacity: 16)
        let entries = (0..<64).map { entry("text \($0)") }
        await withTaskGroup(of: Void.self) { group in
            for worker in 0..<4 {
                group.addTask {
                    for round in 0..<50 {
                        let item = entries[(round * 7 + worker) % entries.count]
                        _ = cache.package(for: item, theme: .default, themeVersion: 0)
                        if round % 10 == 0 { cache.prune(keeping: Set(entries.prefix(32).map(\.id))) }
                    }
                }
            }
        }
        #expect(cache.count <= 16)
    }
}
