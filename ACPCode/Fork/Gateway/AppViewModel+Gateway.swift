import Foundation
import ACP
import ACPClient

/// Applies the gateway's `_acpcode/event` notifications (D-028). A session the app has subscribed to
/// gets all of its updates and permission requests this way and no other (the gateway sends no plain
/// copy). Each event goes through the same path a plain message would: `session/update` through
/// `handleChatUpdate`, a permission request through `handlePermissionRequest`.
extension AppViewModel {
    /// `_acpcode/project/state` (contract C2, D-102). The gateway sends it on the one live connection, which
    /// belongs to the selected server, so the state is recorded for that server. A state of another server
    /// (a late one from a connection being replaced) clears the held states the next time the home is configured.
    func handleGatewayProjectState(_ params: ACP.Value?) {
        guard let state = GatewayProjectState.parse(params),
              let serverId = selectedServerId,
              selectedServerViewModel?.isGatewayServer == true else { return }
        gatewayHome.applyProjectState(state, serverId: serverId)
    }

    func handleGatewayEvent(_ params: ACP.Value?) {
        // A permission request for a session that is not on screen (a session a Shortcut started) still needs to
        // reach the approval inbox and the Live Activity, so the inbox is refreshed for it too.
        if let event = GatewayEvent.parse(params), event.sessionId != sessionId,
           case .permissionRequest = event.action {
            Task { await refreshGatewayApprovals() }
        }
        guard let event = GatewayEvent.parse(params),
              let serverId = selectedServerId,
              let server = selectedServerViewModel,
              server.isGatewayServer,
              event.sessionId == sessionId else { return } // another session: opening it subscribes again
        if server.holdGatewayEvent(sessionId: event.sessionId, seq: event.seq, params: params) { return }

        switch server.acceptGatewayEvent(sessionId: event.sessionId, seq: event.seq) {
        case .duplicate:
            return
        case .gap:
            server.resubscribeGatewaySessionAfterGap(event.sessionId) // from the last event applied
            return
        case .apply:
            break
        }

        // Rows built from this event take ids from its seq, so a reload of the same history keeps them (23.5).
        sessionViewModel?.beginGatewayEvent(seed: "\(event.sessionId)#\(event.seq)")
        defer { sessionViewModel?.endGatewayEvent() }
        switch event.action {
        case .sessionUpdate(let updateParams):
            handleChatUpdate(updateParams)
        case .userPrompt(let updates):
            for update in updates {
                if let text = update["update"]?["content"]?["text"]?.stringValue,
                   server.consumeGatewayPromptEcho(sessionId: event.sessionId, text: text) {
                    continue // this device's own prompt, already on screen
                }
                handleChatUpdate(update)
            }
        case .permissionRequest(let request):
            sessionViewModel?.handlePermissionRequest(request, projectKind: approvalProjectKind(sessionId: event.sessionId))
            Task { await refreshGatewayApprovals() }
        case .turnEnded(let stopReason, _):
            sessionViewModel?.handleStopReason(stopReason ?? "end_turn", serverId: serverId, sessionId: event.sessionId)
            // The agent's title arrives with the first turn: reload the list now, not at the next 15 s poll.
            Task { await gatewayHome.refresh() }
            if let client = server.gatewayClient {
                // Looking at the session: its finished turns are read (D-030).
                let seq = event.seq, id = event.sessionId
                Task { _ = try? await client.markRead(sessionId: id, seq: seq) }
            }
        case .approvalAnswered(let approvalId):
            sessionViewModel?.dismissPermissionRequest(id: .string(approvalId))
            gatewayApprovals.closed(approvalId: approvalId)
        case .other(let method):
            handleGatewayElicitationEvent(event, method: method, server: server) // FR-44, PLAN 6C.3
        }

        ChatPerf.replayEventApplied(event.sessionId)
        if server.gatewayReplayAppliedEvent(sessionId: event.sessionId) {
            finishGatewayReplay(sessionId: event.sessionId)
        }
    }

    /// The kind of the project a session's approval belongs to (FR-56). Servers without projects are ordinary.
    func approvalProjectKind(sessionId: String) -> ApprovalProjectKind {
        guard selectedServerViewModel?.isGatewayServer == true else { return .ordinary }
        let projectId = gatewayHome.sessions.first { $0.sessionId == sessionId }?.projectId
        return ApprovalProjectKind.of(projectId: projectId, in: gatewayHome.projects)
    }

    /// Refreshes the approval inbox after a permission request arrived on the live connection. An approval that
    /// is new in the list gets a local notification when the app is in the background (D-111). A refresh from
    /// launch or reconnect does not, because only a live event means the approval is new now.
    func refreshGatewayApprovals() async {
        let before = Set(gatewayApprovals.approvals.map(\.approvalId))
        await gatewayApprovals.refresh()
        guard let serverId = selectedServerId else { return }
        let appIsActive = ApprovalLocalNotifier.appIsActive
        for approval in gatewayApprovals.approvals where !before.contains(approval.approvalId) {
            let projectName = gatewayHome.projects.first { $0.id == approval.projectId }?.name ?? "Project"
            await ApprovalLocalNotifier.shared.approvalArrived(approval, serverId: serverId, projectName: projectName, appIsActive: appIsActive)
        }
    }
}


extension AppViewModel {
    /// Answers a gateway approval from the in-session card. Returns false when this is not a gateway
    /// request, and the caller sends the plain response as before.
    func answerGatewayApprovalIfNeeded(requestId: ACP.ID, optionId: String) -> Bool {
        guard let server = selectedServerViewModel, server.isGatewayServer,
              case .string(let approvalId) = requestId, approvalId.hasPrefix("acpcode-perm-"),
              let client = server.gatewayClient else { return false }
        Task { @MainActor in
            do {
                try await client.answerApproval(approvalId: approvalId, optionId: optionId)
                sessionViewModel?.dismissPermissionRequest(id: requestId)
                gatewayApprovals.closed(approvalId: approvalId)
            } catch let error as GatewayError where error.isAlreadyClosed {
                sessionViewModel?.dismissPermissionRequest(id: requestId)
                gatewayApprovals.closed(approvalId: approvalId)
                sessionViewModel?.addSystemMessage("This request was already closed: \(error.message)")
            } catch {
                // The options stay on the card so the person can try again.
                sessionViewModel?.addSystemMessage("Could not send the answer: \((error as? GatewayError)?.message ?? error.localizedDescription)")
            }
        }
        return true
    }
}
