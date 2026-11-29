import Foundation

/// The span of a gateway subscribe during which events are history (docs/design/text-performance-plan.md, P1.3).
///
/// The gateway answers a subscribe with `headSeq`, replays every event up to it, and holds back live events until
/// the replay is done (`subscribe.go`). So an event with `seq <= headSeq` is history, and the first event above it
/// is live. While history is applied the app skips the per-event saves and list bumps and does them once at the end.
///
/// The reply that carries `headSeq` can be handled after some replayed events, so the head may be unknown at first.
struct GatewayReplayWindow: Equatable {
    private(set) var headSeq: Int?

    mutating func setHead(_ head: Int) {
        headSeq = head
    }

    /// True once the head is known and the last applied event has reached it.
    func isOver(lastSeq: Int) -> Bool {
        guard let headSeq else { return false }
        return lastSeq >= headSeq
    }
}
