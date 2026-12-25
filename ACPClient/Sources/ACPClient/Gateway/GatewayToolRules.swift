import Foundation
import ACP

// The owner's rules for the MCP tools of the workspace (FR-55, D-140): `_acpcode/mcp/rules/list`, `get` and `set`.
// The gateway's `rules/set` checks the revision the owner read; a stale one is refused, and the app reloads.
//
// Unknown wire values decode to the strictest meaning: a rule that is not `runs` or `asks` is `off`, a class that
// is not `read` or `change` is `send`, and a server state that is not known is `unknown`. Nothing unknown can run.

/// What a tool does. `send` tools can never run unattended (FR-55).
public enum GatewayToolClass: String, Equatable, Hashable, Sendable {
    case read
    case change
    case send

    /// Any value other than `read` or `change` is `send`, the strictest class.
    public init(wire: String) {
        self = GatewayToolClass(rawValue: wire) ?? .send
    }

    public var wire: String { rawValue }
}

/// The owner's rule for a tool. Any value other than `runs` or `asks` is `off`.
public enum GatewayToolRule: String, Equatable, Hashable, Sendable {
    case runs
    case asks
    case off

    public init(wire: String) {
        self = GatewayToolRule(rawValue: wire) ?? .off
    }

    public var wire: String { rawValue }
}

/// How many tools of a server run, ask or are off, by the rule each gets with no routine narrowing.
public struct GatewayRuleCounts: Equatable, Hashable, Sendable {
    public let runs: Int
    public let asks: Int
    public let off: Int

    public init(runs: Int, asks: Int, off: Int) {
        self.runs = runs
        self.asks = asks
        self.off = off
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

/// One MCP server of the gateway's list, with its rule counts. No URL, command, argument or secret.
public struct GatewayRuleServer: Equatable, Hashable, Identifiable, Sendable {
    public let id: String
    public let name: String
    public let state: GatewayRuleServerState
    /// When the state was recorded, RFC 3339 UTC. Nil when the gateway has no record.
    public let since: String?
    public let counts: GatewayRuleCounts
    /// Tools the owner has not reviewed as they are now.
    public let toReview: Int
    public let usedBy: [GatewayRoutineRef]
    /// The admin's sign-in text, when one was set.
    public let signInHelp: String?

    public init(
        id: String, name: String, state: GatewayRuleServerState, since: String? = nil, counts: GatewayRuleCounts,
        toReview: Int, usedBy: [GatewayRoutineRef], signInHelp: String?
    ) {
        self.id = id
        self.name = name
        self.state = state
        self.since = since
        self.counts = counts
        self.toReview = toReview
        self.usedBy = usedBy
        self.signInHelp = signInHelp
    }
}

/// One tool of a server, as the gateway reads it.
public struct GatewayRuleTool: Equatable, Hashable, Sendable {
    public let name: String
    public let title: String
    /// The server's own description of the tool.
    public let description: String
    /// The tool's input schema, as the server sent it (a JSON document in a string).
    public let inputSchema: String
    /// The hash of the definition the owner is shown. A rule of `runs` or `asks` must send it back as `reviewedHash`.
    public let schemaHash: String
    public let toolClass: GatewayToolClass
    public let rule: GatewayToolRule
    /// Reviewed as it is now.
    public let isReviewed: Bool
    /// Reviewed before, and the schema has changed since.
    public let isChanged: Bool
    /// Never reviewed.
    public let isNew: Bool
    /// The owner has marked the tool as one whose effects can be undone. False when the gateway does not say.
    public let reversible: Bool
    /// True when the gateway sent the `reversible` field. An older gateway does not, and the app then neither
    /// blocks Runs for the tool nor sends the field.
    public let reportsReversible: Bool

    public init(
        name: String, title: String, description: String = "", inputSchema: String = "", schemaHash: String = "",
        toolClass: GatewayToolClass, rule: GatewayToolRule, isReviewed: Bool, isChanged: Bool, isNew: Bool,
        reversible: Bool = false, reportsReversible: Bool = false
    ) {
        self.name = name
        self.title = title
        self.description = description
        self.inputSchema = inputSchema
        self.schemaHash = schemaHash
        self.toolClass = toolClass
        self.rule = rule
        self.isReviewed = isReviewed
        self.isChanged = isChanged
        self.isNew = isNew
        self.reversible = reversible
        self.reportsReversible = reportsReversible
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

/// One tool's new rule in a `rules/set` batch. `toolClass` and `reviewedHash` are sent only when set.
public struct GatewayRuleChange: Equatable, Sendable {
    public let name: String
    public let rule: GatewayToolRule
    public let toolClass: GatewayToolClass?
    /// The `schemaHash` the owner was shown. Required for `runs` and `asks` (`setRules` refuses without it); optional
    /// for `off`. Sent only when set.
    public let reviewedHash: String?
    /// The reversible flag to save. Sent only when set. Turning it on (`true`) needs `reviewedHash`, as a rule does.
    public let reversible: Bool?

    public init(
        name: String, rule: GatewayToolRule, toolClass: GatewayToolClass? = nil, reviewedHash: String? = nil,
        reversible: Bool? = nil
    ) {
        self.name = name
        self.rule = rule
        self.toolClass = toolClass
        self.reviewedHash = reviewedHash
        self.reversible = reversible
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

    /// `_acpcode/mcp/rules/set`: saves the batch all or nothing at `revision`, and returns the new revision.
    /// A `runs` or `asks` change without `reviewedHash` is refused here (`reviewRequired`) and nothing is sent.
    /// Other refusals come back as `GatewayProductivityError` (`staleRevision`, `sendCannotRun`, `changed`, ...).
    public func setRules(serverId: String, revision: Int, tools: [GatewayRuleChange]) async throws -> Int {
        let needsReview = tools.contains { change in
            (change.rule != .off || change.reversible == true) && change.reviewedHash == nil
        }
        if needsReview {
            throw GatewayProductivityError.reviewRequired
        }
        let list: [ACP.Value] = tools.map { change in
            var item: [String: ACP.Value] = ["name": .string(change.name), "rule": .string(change.rule.wire)]
            if let toolClass = change.toolClass { item["class"] = .string(toolClass.wire) }
            if let reviewedHash = change.reviewedHash { item["reviewedHash"] = .string(reviewedHash) }
            if let reversible = change.reversible { item["reversible"] = .bool(reversible) }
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
            runs: counts["runs"]?.intValue ?? 0,
            asks: counts["asks"]?.intValue ?? 0,
            off: counts["off"]?.intValue ?? 0
        ),
        toReview: value["toReview"]?.intValue ?? 0,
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
        toolClass: GatewayToolClass(wire: value["class"]?.stringValue ?? ""),
        rule: GatewayToolRule(wire: value["rule"]?.stringValue ?? ""),
        isReviewed: value["reviewed"]?.boolValue ?? false,
        isChanged: value["changed"]?.boolValue ?? false,
        isNew: value["new"]?.boolValue ?? false,
        reversible: value["reversible"]?.boolValue ?? false,
        reportsReversible: value["reversible"]?.boolValue != nil
    )
}
