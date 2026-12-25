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
        guard selectedGatewayHasProductivity, selectedGatewayIsLive,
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

    /// The service for Today, Upcoming and Tasks, which work without the Mac. `key` changes with the connection, so
    /// the caller makes the screen again: a screen never keeps a dead or replaced connection.
    @MainActor
    func agendaScreens() -> (service: any ProductivityService, key: String)? {
        guard selectedGatewayHasProductivity, let serverId = selectedServerId else { return nil }
        let isUp = connectionState == .connected && selectedGatewayIsLive
        let connection = isUp ? selectedServerViewModel?.currentACPService : nil
        let key = Self.agendaKey(serverId: serverId, connection: connection)
        if connection != nil, let live = productivityService() { return (live, key) }
        return (OfflineProductivityService(scope: serverId.uuidString), key)
    }

    static func agendaKey(serverId: UUID, connection: AnyObject?) -> String {
        "\(serverId.uuidString) \(connection.map { "\(ObjectIdentifier($0).hashValue)" } ?? "offline")"
    }
}

// MARK: - Gateway change notices (`_acpcode/productivity/changed`)

/// The approvals inbox reads again when proposals change. It is the only reader of approvals that a notice reaches.
@MainActor
final class ProductivityApprovalsListener: ProductivityChangeListener {
    private weak var app: AppViewModel?

    init(app: AppViewModel) {
        self.app = app
    }

    var changeServerId: String? { nil }
    var reloadsWhileHeld: Bool { true } // approval cards open no screen
    var watchedChanges: Set<GatewayProductivityChange> { [.proposals] }

    func productivityChanged(_ changed: Set<GatewayProductivityChange>) async {
        await app?.refreshGatewayApprovals()
    }
}

extension AppViewModel {
    /// `_acpcode/productivity/changed {what}`: one kind changed on the selected gateway. Only the connection that
    /// carries the notice counts, so the kind is recorded for that server. The screens that show the kind read again
    /// once per burst (`ProductivityChangeHub`). Nothing is written, and the notice is not logged.
    func handleGatewayProductivityChanged(_ params: ACP.Value?) {
        guard let change = GatewayProductivityChange.parse(params),
              let serverId = selectedServerId,
              selectedServerViewModel?.isGatewayServer == true,
              selectedGatewayHasProductivity else { return }
        _ = productivityApprovalsListener // keeps the approvals listener registered
        ProductivityChangeHub.shared.deliver([change], serverId: serverId.uuidString)
    }
}
