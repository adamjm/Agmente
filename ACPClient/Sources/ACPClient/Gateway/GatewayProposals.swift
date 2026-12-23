import Foundation
import ACP

// Stored proposals (D-141, FR-57, plan 12.7): the Asks calls that routine runs stored. The owner lists, reads,
// approves, discards and edits them. Approval sends the argument hash the owner was shown; the gateway runs the
// call once, only if the hash still matches. A proposal is approvable only when it is `pending` and not a rehearsal.

/// The state of a proposal. Any state the app does not know is `unrecognised`, and is never approvable.
public enum GatewayProposalState: Equatable, Hashable, Sendable {
    case pending
    case executing
    case executed
    case failed
    /// The call may or may not have run (the gateway stopped mid-call). It is never retried.
    case unknown
    case discarded
    case expired
    /// A state this app does not know, kept as sent.
    case unrecognised(String)

    public init(wire: String) {
        switch wire {
        case "pending": self = .pending
        case "executing": self = .executing
        case "executed": self = .executed
        case "failed": self = .failed
        case "unknown": self = .unknown
        case "discarded": self = .discarded
        case "expired": self = .expired
        default: self = .unrecognised(wire)
        }
    }

    public var wire: String {
        switch self {
        case .pending: return "pending"
        case .executing: return "executing"
        case .executed: return "executed"
        case .failed: return "failed"
        case .unknown: return "unknown"
        case .discarded: return "discarded"
        case .expired: return "expired"
        case .unrecognised(let raw): return raw
        }
    }
}

/// One stored proposal. `args` is present only from `get`, and nil once the gateway has removed them (D-148).
/// `source` is the quoted text the gateway kept for the review, when it has any.
public struct GatewayProposal: Equatable, Sendable {
    public let id: String
    public let state: GatewayProposalState
    public let runId: String
    public let routineId: String
    public let sessionId: String
    public let serverId: String
    public let tool: String
    /// The rules revision the proposal was made under.
    public let revision: Int
    public let argsHash: String
    public let summary: String
    public let rehearsal: Bool
    /// RFC 3339 UTC.
    public let created: String
    /// RFC 3339 UTC.
    public let expires: String
    public let decidedAt: String?
    public let executedAt: String?
    public let resultCode: String?
    public let args: ACP.Value?
    public let source: ACP.Value?

    /// True only for a pending proposal that is not a rehearsal. The gateway refuses the rest anyway.
    public var canApprove: Bool {
        state == .pending && !rehearsal
    }

    public init(
        id: String, state: GatewayProposalState, runId: String, routineId: String, sessionId: String, serverId: String,
        tool: String, revision: Int, argsHash: String, summary: String, rehearsal: Bool, created: String, expires: String,
        decidedAt: String?, executedAt: String?, resultCode: String?, args: ACP.Value?, source: ACP.Value?
    ) {
        self.id = id
        self.state = state
        self.runId = runId
        self.routineId = routineId
        self.sessionId = sessionId
        self.serverId = serverId
        self.tool = tool
        self.revision = revision
        self.argsHash = argsHash
        self.summary = summary
        self.rehearsal = rehearsal
        self.created = created
        self.expires = expires
        self.decidedAt = decidedAt
        self.executedAt = executedAt
        self.resultCode = resultCode
        self.args = args
        self.source = source
    }

    /// Reads one proposal row. Unknown fields are ignored; a missing required field is an invalid response.
    init(gatewayValue value: ACP.Value) throws {
        let args = value["args"]
        let source = value["source"]
        self.init(
            id: try requireString(value, "id", what: "proposal"),
            state: GatewayProposalState(wire: value["state"]?.stringValue ?? ""),
            runId: value["runId"]?.stringValue ?? "",
            routineId: value["routineId"]?.stringValue ?? "",
            sessionId: value["sessionId"]?.stringValue ?? "",
            serverId: value["serverId"]?.stringValue ?? "",
            tool: try requireString(value, "tool", what: "proposal"),
            revision: try requireInt(value, "revision", what: "proposal"),
            argsHash: try requireString(value, "argsHash", what: "proposal"),
            summary: value["summary"]?.stringValue ?? "",
            rehearsal: value["rehearsal"]?.boolValue ?? false,
            created: try requireString(value, "created", what: "proposal"),
            expires: try requireString(value, "expires", what: "proposal"),
            decidedAt: value["decidedAt"]?.stringValue,
            executedAt: value["executedAt"]?.stringValue,
            resultCode: value["resultCode"]?.stringValue,
            args: nonNullValue(args),
            source: nonNullValue(source)
        )
    }
}

/// One entry of an approve batch: the proposal and the argument hash the owner was shown.
public struct GatewayProposalApproval: Equatable, Sendable {
    public let id: String
    public let argsHash: String

    public init(id: String, argsHash: String) {
        self.id = id
        self.argsHash = argsHash
    }
}

/// What a batch did to one proposal. `state` may be `executing` or still `pending` with `reason` `in_progress`: the
/// gateway holds the answer 5 s at most and still runs the call, so reload the list to see the end. `reason` is set
/// when no call was made (for example `changed`, `expired`, `rehearsal`, `rule_off`, `already_decided`,
/// `server_offline`, `store_error`, `unknown_proposal`).
public struct GatewayProposalResult: Equatable, Sendable {
    public let id: String
    public let state: GatewayProposalState
    public let reason: String?

    public init(id: String, state: GatewayProposalState, reason: String?) {
        self.id = id
        self.state = state
        self.reason = reason
    }
}

extension GatewayWorkspace {
    /// `_acpcode/proposals/list`, oldest first. `state` and `routineId` filter when given.
    public func proposals(state: GatewayProposalState? = nil, routineId: String? = nil) async throws -> [GatewayProposal] {
        var params: [String: ACP.Value] = [:]
        if let state { params["state"] = .string(state.wire) }
        if let routineId { params["routineId"] = .string(routineId) }
        let result = try await call("_acpcode/proposals/list", .object(params))
        guard let rows = result["proposals"]?.arrayValue else { throw GatewayProductivityError.invalidResponse("proposals") }
        return try rows.map(GatewayProposal.init(gatewayValue:))
    }

    /// `_acpcode/proposals/get`: one proposal with its arguments and source.
    public func proposal(id: String) async throws -> GatewayProposal {
        let result = try await call("_acpcode/proposals/get", .object(["id": .string(id)]))
        guard let row = result["proposal"] else { throw GatewayProductivityError.invalidResponse("proposal") }
        return try GatewayProposal(gatewayValue: row)
    }

    /// `_acpcode/proposals/approve`: 1 to 20 entries, each with the hash the owner saw. The gateway refuses an unknown
    /// id for the whole batch; a refusal by a proposal's state comes back as a result with a reason.
    public func approve(_ items: [GatewayProposalApproval]) async throws -> [GatewayProposalResult] {
        let list: [ACP.Value] = items.map { .object(["id": .string($0.id), "argsHash": .string($0.argsHash)]) }
        let result = try await call("_acpcode/proposals/approve", .object(["items": .array(list)]))
        return try parseResults(result)
    }

    /// `_acpcode/proposals/discard`: 1 to 20 ids.
    public func discard(ids: [String]) async throws -> [GatewayProposalResult] {
        let result = try await call("_acpcode/proposals/discard", .object(["ids": .array(ids.map { .string($0) })]))
        return try parseResults(result)
    }

    /// `_acpcode/proposals/edit`: replaces the arguments of a pending proposal and returns it with the revision + 1.
    /// `args` must match the tool's input schema; otherwise `GatewayProductivityError.invalidArguments`.
    public func edit(id: String, argsHash: String, args: [String: ACP.Value]) async throws -> GatewayProposal {
        let params: ACP.Value = .object([
            "id": .string(id),
            "argsHash": .string(argsHash),
            "args": .object(args),
        ])
        let result = try await call("_acpcode/proposals/edit", params)
        guard let row = result["proposal"] else { throw GatewayProductivityError.invalidResponse("proposal") }
        return try GatewayProposal(gatewayValue: row)
    }

    private func parseResults(_ result: ACP.Value) throws -> [GatewayProposalResult] {
        guard let rows = result["results"]?.arrayValue else { throw GatewayProductivityError.invalidResponse("results") }
        return try rows.map { row in
            GatewayProposalResult(
                id: try requireString(row, "id", what: "results"),
                state: GatewayProposalState(wire: row["state"]?.stringValue ?? ""),
                reason: row["reason"]?.stringValue
            )
        }
    }
}

/// A member that is present and not JSON null. JSON null reads as absent.
private func nonNullValue(_ value: ACP.Value?) -> ACP.Value? {
    guard let value else { return nil }
    if case .null = value { return nil }
    return value
}
