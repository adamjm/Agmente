import Foundation
import ACP

// The owner's choice for each tool of the gateway's MCP servers (`_acpcode/mcp/rules/list`, `get` and `set`,
// simplify-build-plan 4.1, D-178). One choice per tool: Off, Ask or Allow. Allow names why it may run without
// asking: the tool only reads, or what it does can be undone. A tool that sends or deletes can only ask.
//
// The gateway's `rules/set` checks the revision the owner read; a stale one is refused, and the app reloads.
//
// Unknown wire values decode to the strictest meaning: a choice that is not `allow` or `ask` is `off`, and a server
// state that is not known is `unknown`. Nothing unknown can run.

/// The extension name the gateway lists in `initialize` when it has the one-choice rules. A gateway without it is
/// older, and the app then does not send the new shape.
public let gatewayToolChoiceExtension = "toolChoice"

/// What a tool gets for a call now. `allow` runs without asking; `ask` holds each call for the owner; `off` is hidden.
public enum GatewayToolChoice: String, Equatable, Hashable, Sendable {
    case off
    case ask
    case allow

    /// Any value other than `allow` or `ask` is `off`: nothing runs.
    public init(wire: String) {
        self = GatewayToolChoice(rawValue: wire) ?? .off
    }

    public var wire: String { rawValue }
}

/// Why the owner allows a tool to run without asking (`because` on the wire).
public enum GatewayToolAllowReason: String, Equatable, Hashable, Sendable {
    /// The tool only reads.
    case reads
    /// What the tool does can be undone.
    case undoable

    public var wire: String { rawValue }
}

/// A tool's new choice in a `rules/set` batch. `allow` always names its reason, so an allow without one cannot be
/// written.
public enum GatewayToolChoiceChange: Equatable, Hashable, Sendable {
    case off
    case ask
    case allow(GatewayToolAllowReason)

    public var choice: GatewayToolChoice {
        switch self {
        case .off: return .off
        case .ask: return .ask
        case .allow: return .allow
        }
    }

    /// The reason sent with an allow, and nil for the other two.
    public var because: GatewayToolAllowReason? {
        if case .allow(let reason) = self { return reason }
        return nil
    }
}

/// The reachability state the gateway reports for a server. Nothing writes reachability yet, so the gateway sends
/// `unknown`. Any other value decodes to `unknown`, the state that asserts nothing.
public enum GatewayRuleServerState: String, Equatable, Hashable, Sendable {
    case ok
    case offline
    case unknown

    public init(wire: String) {
        self = GatewayRuleServerState(rawValue: wire) ?? .unknown
    }
}

/// How many tools of a server are allowed, asked about or off, and how many are new (not yet looked at).
public struct GatewayRuleCounts: Equatable, Hashable, Sendable {
    public let allow: Int
    public let ask: Int
    public let off: Int
    public let new: Int

    public init(allow: Int, ask: Int, off: Int, new: Int) {
        self.allow = allow
        self.ask = ask
        self.off = off
        self.new = new
    }
}

/// A routine that uses a server. Only the id and the name.
public struct GatewayRoutineRef: Equatable, Hashable, Sendable {
    public let routineId: String
    public let name: String

    public init(routineId: String, name: String) {
        self.routineId = routineId
        self.name = name
    }
}

/// One MCP server of the gateway's rules list, with its counts. No URL, command, argument or secret.
public struct GatewayRuleServer: Equatable, Hashable, Identifiable, Sendable {
    public let id: String
    public let name: String
    public let state: GatewayRuleServerState
    /// When the state was recorded, RFC 3339 UTC. Nil when the gateway has no record.
    public let since: String?
    public let counts: GatewayRuleCounts
    public let usedBy: [GatewayRoutineRef]
    /// The admin's sign-in text, when one was set.
    public let signInHelp: String?

    public init(
        id: String, name: String, state: GatewayRuleServerState, since: String? = nil, counts: GatewayRuleCounts,
        usedBy: [GatewayRoutineRef], signInHelp: String?
    ) {
        self.id = id
        self.name = name
        self.state = state
        self.since = since
        self.counts = counts
        self.usedBy = usedBy
        self.signInHelp = signInHelp
    }
}

/// One tool of a server, as the gateway reads it.
public struct GatewayRuleTool: Equatable, Hashable, Sendable {
    public let name: String
    public let title: String
    /// The server's own description of the tool. Untrusted text: shown as plain text only.
    public let description: String
    /// The tool's input schema, as the server sent it (a JSON document in a string).
    public let inputSchema: String
    /// The hash of the definition the owner is shown. A choice other than `off` must send it back as `reviewedHash`.
    public let schemaHash: String
    /// What a call gets now.
    public let choice: GatewayToolChoice
    /// The tool has no review of its present definition. It starts at `ask` and is marked until the owner saves it.
    public let isNew: Bool
    /// False when the tool sends or deletes: it can only ask (`allow` is refused for it).
    public let canAllow: Bool

    public init(
        name: String, title: String, description: String = "", inputSchema: String = "", schemaHash: String = "",
        choice: GatewayToolChoice, isNew: Bool, canAllow: Bool
    ) {
        self.name = name
        self.title = title
        self.description = description
        self.inputSchema = inputSchema
        self.schemaHash = schemaHash
        self.choice = choice
        self.isNew = isNew
        self.canAllow = canAllow
    }
}

/// A server's revision and its tools, as `rules/get` returns them.
public struct GatewayRuleSet: Equatable, Sendable {
    public let revision: Int
    public let tools: [GatewayRuleTool]

    public init(revision: Int, tools: [GatewayRuleTool]) {
        self.revision = revision
        self.tools = tools
    }
}

/// One tool's new choice in a `rules/set` batch. `reviewedHash` is sent only when set.
public struct GatewayRuleChange: Equatable, Sendable {
    public let name: String
    public let change: GatewayToolChoiceChange
    /// The `schemaHash` the owner was shown. Required for `ask` and `allow` (`setRules` refuses without it); optional
    /// for `off`. Sent only when set.
    public let reviewedHash: String?

    public init(name: String, change: GatewayToolChoiceChange, reviewedHash: String? = nil) {
        self.name = name
        self.change = change
        self.reviewedHash = reviewedHash
    }
}

extension GatewayWorkspace {
    /// `_acpcode/mcp/rules/list`: every server of the gateway's list, with its counts.
    public func rulesServers() async throws -> [GatewayRuleServer] {
        let result = try await call("_acpcode/mcp/rules/list", .object([:]))
        guard let servers = result["servers"]?.arrayValue else { throw GatewayProductivityError.invalidResponse("servers") }
        return try servers.map(parseRuleServer)
    }

    /// `_acpcode/mcp/rules/get`: the server's revision and its tools.
    public func rules(serverId: String) async throws -> GatewayRuleSet {
        let result = try await call("_acpcode/mcp/rules/get", .object(["serverId": .string(serverId)]))
        let revision = try requireInt(result, "revision", what: "revision")
        guard let tools = result["tools"]?.arrayValue else { throw GatewayProductivityError.invalidResponse("tools") }
        return GatewayRuleSet(revision: revision, tools: try tools.map(parseRuleTool))
    }

    /// `_acpcode/mcp/servers/setDefault`: whether new sessions get this server (simplify 4.1). It changes nothing else
    /// of the entry and needs no signature, so it works for programs too. Returns what the gateway now holds.
    public func setServerDefault(serverId: String, enabled: Bool) async throws -> Bool {
        let result = try await call("_acpcode/mcp/servers/setDefault",
                                    .object(["id": .string(serverId), "enabled": .bool(enabled)]))
        guard let now = result["defaultEnabled"]?.boolValue else {
            throw GatewayProductivityError.invalidResponse("defaultEnabled")
        }
        return now
    }

    /// `_acpcode/mcp/rules/set`: saves the batch all or nothing at `revision`, and returns the new revision.
    /// An `ask` or `allow` change without `reviewedHash` is refused here (`reviewRequired`) and nothing is sent.
    /// Other refusals come back as `GatewayProductivityError` (`staleRevision`, `sendCannotRun`, `needsReason`, ...).
    public func setRules(serverId: String, revision: Int, tools: [GatewayRuleChange]) async throws -> Int {
        let needsReview = tools.contains { $0.change.choice != .off && $0.reviewedHash == nil }
        if needsReview {
            throw GatewayProductivityError.reviewRequired
        }
        let list: [ACP.Value] = tools.map { change in
            var item: [String: ACP.Value] = ["name": .string(change.name), "choice": .string(change.change.choice.wire)]
            if let because = change.change.because { item["because"] = .string(because.wire) }
            if let reviewedHash = change.reviewedHash { item["reviewedHash"] = .string(reviewedHash) }
            return .object(item)
        }
        let params: ACP.Value = .object([
            "serverId": .string(serverId),
            "revision": .int(revision),
            "tools": .array(list),
        ])
        let result = try await call("_acpcode/mcp/rules/set", params)
        return try requireInt(result, "revision", what: "revision")
    }
}

private func parseRuleServer(_ value: ACP.Value) throws -> GatewayRuleServer {
    let counts = value["counts"] ?? .object([:])
    let usedBy: [GatewayRoutineRef] = (value["usedBy"]?.arrayValue ?? []).compactMap { ref in
        guard let id = ref["routineId"]?.stringValue else { return nil }
        return GatewayRoutineRef(routineId: id, name: ref["name"]?.stringValue ?? "")
    }
    return GatewayRuleServer(
        id: try requireString(value, "id", what: "servers"),
        name: value["name"]?.stringValue ?? "",
        state: GatewayRuleServerState(wire: value["state"]?.stringValue ?? "unknown"),
        since: value["since"]?.stringValue,
        counts: GatewayRuleCounts(
            allow: counts["allow"]?.intValue ?? 0,
            ask: counts["ask"]?.intValue ?? 0,
            off: counts["off"]?.intValue ?? 0,
            new: counts["new"]?.intValue ?? 0
        ),
        usedBy: usedBy,
        signInHelp: value["signInHelp"]?.stringValue
    )
}

private func parseRuleTool(_ value: ACP.Value) throws -> GatewayRuleTool {
    GatewayRuleTool(
        name: try requireString(value, "name", what: "tools"),
        title: value["title"]?.stringValue ?? "",
        description: value["description"]?.stringValue ?? "",
        inputSchema: value["inputSchema"]?.stringValue ?? "",
        schemaHash: value["schemaHash"]?.stringValue ?? "",
        choice: GatewayToolChoice(wire: value["choice"]?.stringValue ?? ""),
        isNew: value["isNew"]?.boolValue ?? false,
        canAllow: value["canAllow"]?.boolValue ?? false
    )
}
