import Foundation
import ACP
import ACPClient

/// Classifies wire messages that carry streamed agent output (D-136). Such a message only adds text to the
/// open chat, so it must not redraw the app shell. Everything else keeps the full redraw.
enum StreamingTraffic {
    /// ACP: a `session/update` notification, or a gateway `_acpcode/event` that wraps one. Codex app-server
    /// messages arrive in the same wire type: a streamed delta there is a method such as
    /// `item/agentMessage/delta`, `item/commandExecution/outputDelta` or `codex/event/plan_delta`.
    static func isStreamingContent(_ message: ACPWireMessage) -> Bool {
        guard case .notification(let notification) = message else { return false }
        if notification.method == "session/update" { return true }
        if notification.method == GatewayEvent.method {
            return notification.params.objectValue?["message"]?.objectValue?["method"]?.stringValue == "session/update"
        }
        return notification.method.lowercased().hasSuffix("delta")
    }
}
