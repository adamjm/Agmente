import Foundation
import ACPClient

/// One MCP server on the Tools screen: its tools and rule state, and its entry in the gateway's list when that list
/// could be read. The entry has no secret, command or argument (`GatewayMCPServer`).
struct ToolsServer: Identifiable, Equatable {
    var server: ProdServer
    var entry: GatewayMCPServer?

    var id: String { server.id }
}

/// What the Tools screens ask of the gateway for the tools of its MCP servers (simplify 4.2). Settings and Productivity
/// use the same calls, so a choice made in one is the choice in the other.
protocol ToolsService: AnyObject {
    /// Every server of the gateway's rules list, with its tools. A tool's review state is read now, and the next
    /// `saveRules` checks against it.
    func toolsServers() async throws -> [ToolsServer]
    /// Saves each tool's choice (Off, Ask or Allow with its reason) against the revision last read. Nothing is saved
    /// for a tool whose choice did not change and that has been reviewed.
    func saveRules(serverId: String, tools: [ProdTool]) async throws
    /// Whether new sessions get the server. It changes nothing else of the entry and needs no signature, so it works for
    /// every kind of server. Returns what the gateway now holds.
    func setDefault(serverId: String, enabled: Bool) async throws -> Bool
}
