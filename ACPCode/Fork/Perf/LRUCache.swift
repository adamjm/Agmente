import Foundation

/// A least-recently-used cache with a hard entry cap (docs/design/text-performance-plan.md, P3.3).
///
/// Not thread-safe: the owner holds its own lock around every call. Reads count as use, so `value(for:)` mutates.
///
/// Recency is tracked with a log of `(key, tick)` records instead of a linked list. A record is live when its tick
/// equals the tick stored for the key. Eviction pops records from the front until it finds a live one. The log is
/// rebuilt from the live entries when the dead front or the stale records outgrow the live ones, so its length
/// stays within a small multiple of `capacity` and every call is amortised O(1).
struct LRUCache<Key: Hashable, Value> {
    private(set) var capacity: Int
    private var storage: [Key: (value: Value, tick: UInt64)] = [:]
    private var order: [(key: Key, tick: UInt64)] = []
    private var head = 0
    private var clock: UInt64 = 0

    init(capacity: Int) {
        precondition(capacity > 0, "LRUCache needs a positive capacity")
        self.capacity = capacity
    }

    /// Raises the capacity to at least `newCapacity`. A smaller value is ignored, so the cap never shrinks.
    mutating func grow(to newCapacity: Int) {
        if newCapacity > capacity { capacity = newCapacity }
    }

    var count: Int { storage.count }

    /// Length of the recency log, dead records included. For tests that check the log stays bounded.
    var recordCount: Int { order.count }

    /// Whether `key` is stored. Does not count as use.
    func contains(_ key: Key) -> Bool {
        storage[key] != nil
    }

    /// The value for `key`, marked as most recently used.
    mutating func value(for key: Key) -> Value? {
        guard let entry = storage[key] else { return nil }
        clock += 1
        storage[key] = (entry.value, clock)
        order.append((key, clock))
        compactIfNeeded()
        return entry.value
    }

    /// Stores `value` as most recently used and evicts the least recently used entries beyond `capacity`.
    mutating func set(_ value: Value, for key: Key) {
        clock += 1
        storage[key] = (value, clock)
        order.append((key, clock))
        while storage.count > capacity, evictOldest() {}
        compactIfNeeded()
    }

    /// Removes every entry whose key matches `shouldRemove`.
    mutating func removeAll(where shouldRemove: (Key) -> Bool) {
        storage = storage.filter { !shouldRemove($0.key) }
        compactIfNeeded()
    }

    mutating func removeAll() {
        storage.removeAll()
        order.removeAll()
        head = 0
    }

    /// Keys from the next one to be evicted to the most recently used. For tests.
    var keysLeastToMostRecent: [Key] {
        storage.sorted { $0.value.tick < $1.value.tick }.map(\.key)
    }

    @discardableResult
    private mutating func evictOldest() -> Bool {
        while head < order.count {
            let record = order[head]
            head += 1
            if storage[record.key]?.tick == record.tick {
                storage.removeValue(forKey: record.key)
                return true
            }
        }
        return false
    }

    private mutating func compactIfNeeded() {
        let live = order.count - head
        let deadFront = head > 64 && head > live
        let staleTail = live > storage.count * 2 + 64
        guard deadFront || staleTail else { return }
        order = storage.sorted { $0.value.tick < $1.value.tick }.map { ($0.key, $0.value.tick) }
        head = 0
    }
}
