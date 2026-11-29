import Foundation
import os

/// Signpost intervals for the large-text path (docs/design/text-performance-plan.md, P0.1).
/// They show in Instruments under the "Chat" category of subsystem `com.acpcode.app`, next to the
/// existing "markdown parse" interval. The cost of an idle signpost is negligible, so these stay in release builds.
enum ChatPerf {
    static let signposter = OSSignposter(subsystem: "com.acpcode.app", category: "Chat")

    /// Runs `body` inside a named interval.
    @inline(__always)
    static func interval<T>(_ name: StaticString, _ body: () throws -> T) rethrows -> T {
        try signposter.withIntervalSignpost(name) { try body() }
    }

    /// Begins an interval that ends in another function (pair with `end`).
    @inline(__always)
    static func begin(_ name: StaticString) -> OSSignpostIntervalState {
        signposter.beginInterval(name)
    }

    /// Ends an interval started with `begin`.
    @inline(__always)
    static func end(_ name: StaticString, _ state: OSSignpostIntervalState) {
        signposter.endInterval(name, state)
    }

    /// Marks a single occurrence (a skipped call, a dropped render pass). Instruments counts the marks.
    @inline(__always)
    static func event(_ name: StaticString) {
        signposter.emitEvent(name)
    }

    private static let replayLock = NSLock()
    private static var replays: [String: (state: OSSignpostIntervalState, events: Int)] = [:]

    /// Starts the "gateway replay" interval of a session (the subscribe answered with history ahead of it).
    /// A replay still open for the session is ended first, marked as superseded.
    static func replayStarted(_ sessionId: String) {
        replayLock.lock()
        defer { replayLock.unlock() }
        if let old = replays[sessionId] {
            signposter.endInterval("gateway replay", old.state, "superseded")
        }
        replays[sessionId] = (signposter.beginInterval("gateway replay"), 0)
    }

    /// Counts one history event applied for a session with an open replay interval.
    static func replayEventApplied(_ sessionId: String) {
        replayLock.lock()
        defer { replayLock.unlock() }
        replays[sessionId]?.events += 1
    }

    /// Ends the replay interval of a session at its last history event, with the event count as the message.
    static func replayFinished(_ sessionId: String) {
        replayLock.lock()
        defer { replayLock.unlock() }
        guard let replay = replays.removeValue(forKey: sessionId) else { return }
        signposter.endInterval("gateway replay", replay.state, "\(replay.events, privacy: .public) events")
    }
}
