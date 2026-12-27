import Foundation
import SwiftUI
import ACPClient

/// The entry point for the Tools screen (simplify 4.2). The row is offered only for a gateway: a plain ACP server has
/// no gateway MCP servers to choose from.
enum MCPEntryPoint {
    /// True when the More menu and Settings should offer "Tools" for the selected server.
    static func showsServersRow(isGateway: Bool) -> Bool {
        isGateway
    }

    /// What the Settings Tools section shows for the selected connection.
    static func settingsMode(hasSelection: Bool, isGateway: Bool) -> MCPSettingsMode {
        guard hasSelection else { return .selectConnection }
        return showsServersRow(isGateway: isGateway) ? .servers : .hidden
    }

    /// True when the gateway offers the `toolChoice` extension. An older gateway gets the notice on the Tools screen,
    /// and the new rules shape is never sent to it (simplify 4.1).
    static func supportsToolChoice(_ info: GatewayInfo?) -> Bool {
        info?.supports(gatewayToolChoiceExtension) == true
    }
}

/// The Settings Tools section for the selected connection.
enum MCPSettingsMode: Equatable {
    /// No connection is selected, so the section asks for one first.
    case selectConnection
    /// A gateway connection: the Tools screen.
    case servers
    /// A plain ACP connection has no MCP servers, so the section is not shown.
    case hidden
}
