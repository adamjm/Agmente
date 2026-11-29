import Foundation

/// Lets only the newest of many queued passes run (docs/design/text-performance-plan.md, P2.1).
///
/// A streamed reply publishes `chatMessages` once per chunk and each publish queues a full render pass. Passes run in
/// order on a serial queue, so a fast stream backs up and the screen shows old snapshots. With this gate a pass
/// asks `isCurrent` before it maps and before it applies, and a pass that a newer one replaced does nothing.
/// `begin()` is called from any thread; `isCurrent` too.
final class LatestWinsGate: @unchecked Sendable {
    private let lock = NSLock()
    private var latest = 0

    /// Starts a pass and returns its ticket. Every earlier ticket is stale from now on.
    func begin() -> Int {
        lock.lock()
        defer { lock.unlock() }
        latest += 1
        return latest
    }

    func isCurrent(_ ticket: Int) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        guard ticket == latest else {
            ChatPerf.event("render pass dropped")
            return false
        }
        return true
    }
}
