import Foundation
import MarkdownParser
import MarkdownView

final class ChatMarkdownPackageCache {
    /// The cap on cached packages, least recently used out first (docs/design/text-performance-plan.md, P3.3).
    ///
    /// One package holds the parsed blocks, highlighted code and rendered math of one entry, at most
    /// `maxMarkdownCharacters` of source after the P3.1 cut. 1,024 covers a long session's assistant entries, so a
    /// layout pass that reads every row does not evict rows it has yet to read. Above that count, rows far from
    /// the screen are parsed again when they are next needed. This number is a bound chosen from entry counts,
    /// not from a memory measurement: no profile was run.
    static let defaultCapacity = 1024

    private struct CacheEntry {
        let contentHash: Int
        let themeVersion: Int
        /// Whether the package was made from the full text, because the person expanded the entry.
        let showsFullText: Bool
        let package: MarkdownTextView.PreprocessedContent
    }

    private var cache: LRUCache<String, CacheEntry>
    private let lock = NSLock()
    /// Parses done by this cache, guarded by `lock`. Read by tests through `parseCount`.
    private var parsedTotal = 0
    /// Cuts very long entries before parsing. Nil keeps the full text (tests of the cache alone).
    private let longMessages: LongMessagePolicy?

    init(capacity: Int = ChatMarkdownPackageCache.defaultCapacity, longMessages: LongMessagePolicy? = nil) {
        cache = LRUCache(capacity: capacity)
        self.longMessages = longMessages
    }

    /// The rendered package for a chat entry. The key is the entry's own content hash and a theme version the caller
    /// bumps when the theme changes. Earlier code hashed the whole message and described the whole theme on every
    /// call, which ran for every row on every configure (fix 2, the scroll path).
    ///
    /// An entry longer than the policy's limit is parsed as its cut prefix until the person expands it.
    func package(
        for entry: ChatEntry,
        theme: MarkdownTheme,
        themeVersion: Int
    ) -> MarkdownTextView.PreprocessedContent {
        let showsFullText = longMessages?.isExpanded(entry.id) ?? true
        lock.lock()
        if let cached = cache.value(for: entry.id),
           cached.contentHash == entry.contentHash,
           cached.themeVersion == themeVersion,
           cached.showsFullText == showsFullText
        {
            lock.unlock()
            return cached.package
        }
        lock.unlock()

        let text = longMessages?.displayText(id: entry.id, text: entry.text) ?? entry.text
        // A parse on main is the case D-121 left open, so it gets its own interval name.
        let package: MarkdownTextView.PreprocessedContent
        if Thread.isMainThread {
            package = ChatPerf.interval("markdown parse on main") { Self.parse(text, theme: theme) }
        } else {
            package = ChatPerf.interval("markdown parse") { Self.parse(text, theme: theme) }
        }

        lock.lock()
        parsedTotal += 1
        cache.set(
            CacheEntry(
                contentHash: entry.contentHash,
                themeVersion: themeVersion,
                showsFullText: showsFullText,
                package: package
            ),
            for: entry.id
        )
        lock.unlock()

        return package
    }

    /// Raises the capacity to at least `count`, so a pass that parses `count` entries does not evict its own
    /// packages. The capacity never shrinks.
    func ensureCapacity(_ count: Int) {
        lock.lock()
        cache.grow(to: count)
        lock.unlock()
    }

    /// Drops every package of an entry id that is not in `liveIds`.
    func prune(keeping liveIds: Set<String>) {
        lock.lock()
        cache.removeAll(where: { !liveIds.contains($0) })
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

    /// The number of parses this cache has made. For tests: an unchanged row must not parse again.
    var parseCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return parsedTotal
    }

    /// Whether a package is cached for `id`, without marking it used. For tests.
    func contains(entryId: String) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return cache.keysLeastToMostRecent.contains(entryId)
    }

    private static func parse(_ text: String, theme: MarkdownTheme) -> MarkdownTextView.PreprocessedContent {
        MarkdownTextView.PreprocessedContent(parserResult: MarkdownParser().parse(text), theme: theme)
    }
}
