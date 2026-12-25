import Foundation

extension AppViewModel {
    /// Reads a link and selects the server it names. The caller then opens the session. A link to a
    /// server this device does not know changes nothing.
    func resolveDeepLink(_ url: URL) -> DeepLinkOutcome {
        guard let link = DeepLink.parse(url) else { return .invalid }
        switch link {
        case .session(let serverId, let sessionId):
            guard servers.contains(where: { $0.id == serverId }) else { return .unknownServer }
            
            if selectedServerId != serverId { selectServer(serverId) }
            return .open(sessionId: sessionId)
        case .productivity(let page):
            // Only the selected gateway's workspace has these pages; it is checked, never changed here.
            switch selectedProductivityReadiness {
            case .available: return .productivity(page)
            case .unavailable: return .productivityUnavailable
            case .unknown: return .productivityPending(page)
            }
        }
    }

    /// `gatewayInfos` is published and is set in the same step as the server's "initialize applied" flag,
    /// so a view that watches this value sees it change when the answer arrives. Until then the phone's copy
    /// of the gateway's identity does not count: a link waits for the server's own answer.
    var selectedProductivityReadiness: ProductivityReadiness {
        // No server, or a Codex server: there is no workspace to wait for.
        if let server = selectedServerViewModel, !server.hasAppliedInitializeResult { return .unknown }
        return selectedGatewayHasProductivity ? .available : .unavailable
    }
}
