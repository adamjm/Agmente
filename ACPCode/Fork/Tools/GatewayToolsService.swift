import Foundation
import ACPClient

/// The gateway's tools, over a live connection (simplify 4.2, D-178). The rules are read with `mcp/rules/*`, and the
/// gateway's list with `mcp/servers/list` for each server's entry. A save sends the revision and the hash the owner was
/// shown, so the gateway saves exactly what was on screen.
@MainActor
final class GatewayToolsService: ToolsService {
    /// The rules of one server as the owner last read them, by tool name.
    private struct ShownRules {
        var revision: Int
        var tools: [String: GatewayRuleTool]
    }

    /// Refused on the phone before anything is sent: a tool that sends or deletes can only ask.
    static let stillAsksText = GatewayProductivityError.sendCannotRun.message

    let workspace: GatewayWorkspace
    private let mcpServers: () async throws -> [GatewayMCPServer]
    private let isCurrent: () -> Bool
    private var shownRules: [String: ShownRules] = [:]

    init(workspace: GatewayWorkspace,
         mcpServers: @escaping () async throws -> [GatewayMCPServer],
         isCurrent: @escaping () -> Bool) {
        self.workspace = workspace
        self.mcpServers = mcpServers
        self.isCurrent = isCurrent
    }

    func toolsServers() async throws -> [ToolsServer] {
        try requireCurrent()
        let listed = try await gateway { try await self.workspace.rulesServers() }
        // The entries add the default switch and the address. A list that cannot be read leaves the tools on screen.
        let entries = (try? await mcpServers()) ?? []
        let entryById = Dictionary(entries.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
        var out: [ToolsServer] = []
        for server in listed {
            let ruleSet = try await gateway { try await self.workspace.rules(serverId: server.id) }
            shownRules[server.id] = ShownRules(
                revision: ruleSet.revision,
                tools: Dictionary(ruleSet.tools.map { ($0.name, $0) }, uniquingKeysWith: { first, _ in first })
            )
            let offline = server.state == .offline
            let prod = ProdServer(
                id: server.id,
                name: server.name.isEmpty ? server.id : server.name,
                isReachable: !offline,
                unreachableSince: offline ? server.since.flatMap(GatewayProductivityService.date) : nil,
                tools: ruleSet.tools.map { Self.prodTool($0, revision: ruleSet.revision) },
                usedByRoutines: server.usedBy.map { $0.name.isEmpty ? $0.routineId : $0.name },
                signInHelp: server.signInHelp
            )
            out.append(ToolsServer(server: prod, entry: entryById[server.id]))
        }
        return out
    }

    func saveRules(serverId: String, tools: [ProdTool]) async throws {
        try requireCurrent()
        guard let shown = shownRules[serverId] else { throw ProductivityError.staleVersion }
        var changes: [GatewayRuleChange] = []
        for tool in tools {
            // Another screen may have read the rules again since this one did. Only what is on screen is saved.
            guard let read = shown.tools[tool.name], tool.revision == shown.revision, tool.schemaHash == read.schemaHash
            else { throw ProductivityError.staleVersion }
            // Nothing chosen and nothing new: the choice on screen is the one the gateway has, so there is nothing to
            // send. An Allow whose reason was not read again keeps the reason the gateway holds.
            if Self.prodRule(read.choice) == tool.rule, tool.allowReason == nil, !read.isNew { continue }
            let change: GatewayToolChoiceChange
            switch tool.rule {
            case .off:
                change = .off
            case .asks:
                change = .ask
            case .runs:
                guard read.canAllow else { throw ProductivityError.refused(Self.stillAsksText) }
                guard let reason = tool.allowReason else {
                    throw ProductivityError.refused(GatewayProductivityError.needsReason.message)
                }
                change = .allow(Self.gatewayReason(reason))
            }
            // A new tool is reviewed by saving it, even as Off, so the gateway gets the hash the owner read. An
            // Off choice on a reviewed tool needs no hash (the gateway's rule for Off).
            let reviewing = change != .off || read.isNew
            changes.append(GatewayRuleChange(
                name: tool.name,
                change: change,
                reviewedHash: reviewing ? read.schemaHash : nil
            ))
        }
        guard !changes.isEmpty else { return }

        let revision = try await gateway {
            try await self.workspace.setRules(serverId: serverId, revision: shown.revision, tools: changes)
        }
        var updated = shown
        updated.revision = revision
        for change in changes {
            guard let old = updated.tools[change.name] else { continue }
            updated.tools[change.name] = GatewayRuleTool(
                name: old.name, title: old.title, description: old.description, inputSchema: old.inputSchema,
                schemaHash: old.schemaHash, choice: change.change.choice, isNew: false, canAllow: old.canAllow
            )
        }
        shownRules[serverId] = updated
    }

    func setDefault(serverId: String, enabled: Bool) async throws -> Bool {
        try requireCurrent()
        return try await gateway { try await self.workspace.setServerDefault(serverId: serverId, enabled: enabled) }
    }

    /// Which server the gateway reads for tasks and calendar. Nil when the gateway predates the answer.
    func agendaSources() async throws -> GatewayAgendaSources? {
        try requireCurrent()
        return try await gateway { try await self.workspace.info() }.sources
    }

    /// What the gateway would read from a server for one kind. Nothing is stored here.
    func sourceProposal(serverId: String, kind: GatewaySourceKind) async throws -> GatewaySourceProposal {
        try requireCurrent()
        return try await gateway { try await self.workspace.proposeSource(serverId: serverId, kind: kind) }
    }

    func clearSource(serverId: String, kind: GatewaySourceKind) async throws {
        try requireCurrent()
        try await gateway { try await self.workspace.clearSource(serverId: serverId, kind: kind) }
    }

    // MARK: Mapping

    static func prodRule(_ choice: GatewayToolChoice) -> ProdRule {
        switch choice {
        case .allow: return .runs
        case .ask: return .asks
        case .off: return .off
        }
    }

    static func gatewayReason(_ reason: ProdAllowReason) -> GatewayToolAllowReason {
        switch reason {
        case .reads: return .reads
        case .undoable: return .undoable
        }
    }

    /// A tool as the screens show it. A new tool is shown as the gateway gives it: it asks, and is marked new.
    static func prodTool(_ tool: GatewayRuleTool, revision: Int) -> ProdTool {
        ProdTool(
            name: tool.name,
            title: tool.title.isEmpty ? tool.name : tool.title,
            rule: prodRule(tool.choice),
            isNew: tool.isNew,
            canAllow: tool.canAllow,
            definition: tool.description,
            schema: tool.inputSchema,
            schemaHash: tool.schemaHash,
            revision: revision,
            allowReason: nil
        )
    }

    // MARK: Helpers

    private func requireCurrent() throws {
        guard isCurrent() else {
            throw ProductivityError.refused("The connection to this gateway changed. Nothing was sent. Open the item again.")
        }
    }

    /// Runs one gateway call and maps the gateway's refusals to the screens' errors, as the productivity screens do.
    private func gateway<T>(_ body: () async throws -> T) async throws -> T {
        do {
            return try await body()
        } catch let error as GatewayProductivityError {
            throw GatewayProductivityService.productivityError(error)
        } catch let error as ProductivityError {
            throw error
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            throw ProductivityError.offline
        }
    }
}
