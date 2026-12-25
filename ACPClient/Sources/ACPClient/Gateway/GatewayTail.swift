import Foundation
import ACP

// The tail replay (goals plan 23.5, part D; gateway extension `tail`). A cold open asks for the last few turns only.
// The answer says where the events start (`fromSeq`), how many turns come before them (`turnsBefore`, so turn numbers
// stay right), and the session state that was logged before that point (`state`).

/// The answer of `_acpcode/sessions/subscribe`. Without `tailTurns` the gateway sends the whole log, so `fromSeq` is 1,
/// `turnsBefore` is 0 and `state` is empty.
public struct GatewaySubscription: Equatable, Sendable {
    public let headSeq: Int
    public let fromSeq: Int
    public let turnsBefore: Int
    /// Logged messages before `fromSeq` that set the session's state (commands, mode, config, usage, title, plan).
    /// Each is a message as the gateway logs it, for example `{method: "session/update", params: ...}`.
    public let state: [ACP.Value]

    public init(headSeq: Int, fromSeq: Int = 1, turnsBefore: Int = 0, state: [ACP.Value] = []) {
        self.headSeq = headSeq
        self.fromSeq = max(fromSeq, 1)
        self.turnsBefore = max(turnsBefore, 0)
        self.state = state
    }

    /// Reads the answer. A missing `headSeq` is an invalid answer; the tail fields default as above when absent.
    public init(gatewayValue value: ACP.Value) throws {
        guard let head = value["headSeq"]?.intValue else { throw GatewayError.invalidResponse("headSeq") }
        self.init(
            headSeq: head,
            fromSeq: value["fromSeq"]?.intValue ?? 1,
            turnsBefore: value["turnsBefore"]?.intValue ?? 0,
            state: value["state"]?.arrayValue ?? []
        )
    }
}

extension GatewayClient {
    /// `_acpcode/sessions/subscribe` with an optional tail: `tailTurns` (1 to 50) asks for the last turns only. Nil
    /// asks for the whole log, and the key is then left out, as before.
    @discardableResult
    public func subscribe(sessionId: String, afterSeq: Int, tailTurns: Int?) async throws -> GatewaySubscription {
        var params: [String: ACP.Value] = ["sessionId": .string(sessionId), "afterSeq": .int(afterSeq)]
        if let tailTurns { params["tailTurns"] = .int(tailTurns) }
        let result = try await call("_acpcode/sessions/subscribe", .object(params))
        return try GatewaySubscription(gatewayValue: result)
    }
}
