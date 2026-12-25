import Foundation

/// How much of a session's log a cold open loads (goals plan 23.5, part D). A cold open loads the last 5 turns;
/// "Load earlier messages" loads 20, then all of them. Pure, so the steps are tested without a gateway.
enum GatewayTailLoad: Equatable {
    case turns(Int)
    case all

    static let openTurns = 5
    static let widerTurns = 20

    /// The `tailTurns` to send, or nil for the whole log.
    var tailTurns: Int? {
        switch self {
        case .turns(let count): return count
        case .all: return nil
        }
    }

    /// The next, wider load, or nil when the whole log is already loaded.
    static func earlier(than current: GatewayTailLoad) -> GatewayTailLoad? {
        switch current {
        case .turns(let count) where count < widerTurns: return .turns(widerTurns)
        case .turns: return .all
        case .all: return nil
        }
    }
}
