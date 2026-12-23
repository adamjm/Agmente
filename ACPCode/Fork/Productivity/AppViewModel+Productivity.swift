import Foundation
import ACP
import ACPClient

/// The productivity workspace of the selected gateway (D-138). Built from the live connection the app already holds.
extension AppViewModel {
    /// True when the selected gateway reports the `productivity` extension.
    var selectedGatewayHasProductivity: Bool {
        selectedGatewayInfo?.supports("productivity") == true
    }

    /// Screens bound to the selected gateway's current connection, or nil when there is no workspace or no connection.
    /// Approvals made from these screens are refused once the app moves to another connection.
    @MainActor
    func productivityService() -> GatewayProductivityService? {
        guard selectedGatewayHasProductivity,
              let serverId = selectedServerId,
              let server = selectedServerViewModel,
              let acp = server.currentACPService else { return nil }
        return GatewayProductivityService(
            workspace: GatewayWorkspace(acp),
            scope: serverId.uuidString,
            isCurrent: { [weak self, weak server] in
                self?.selectedServerId == serverId && server?.currentACPService === acp
            },
            startSession: { [weak server] request in
                guard let server, let live = server.currentACPService else { throw ProductivityError.offline }
                // The workspace's own MCP entries only (D-142): a phone entry list is never sent here.
                let payload = ACPSessionCreatePayload(
                    workingDirectory: request.cwd,
                    mcpServers: [],
                    meta: [
                        GatewayMCPChoice.metaKey: .array(request.mcpIDs.map { .string($0) }),
                        "acpcode/runner": .string(request.runner),
                    ]
                )
                let response = try await live.createSession(payload)
                guard let sessionId = response.resultValue?.objectValue?["sessionId"]?.stringValue else {
                    throw ProductivityError.refused("The session did not start. Try again.")
                }
                return sessionId
            }
        )
    }
}
