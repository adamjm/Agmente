import Foundation
import ACP
import ACPClient

/// Server Logs lines for outgoing gateway requests that are not encoded in full (D-132).
///
/// A subscribe request went through `JSONRPCFormatter.compact` (two encodes and a base64 scan) and the log's
/// `updatesCache` copy on the main thread, and it ran thousands of times in the second iPhone Air trace (16% of
/// main-thread samples). The line names the method, the session and `afterSeq`, which is all the payload held.
enum GatewayWireLog {
    static let subscribeMethod = "_acpcode/sessions/subscribe"

    /// The short line for an outgoing request, or nil when the request is logged in full as before.
    /// A subscribe is always summarised. Any other request is summarised while the session it names has a gateway
    /// replay pending (`replayPending` answers for a session id).
    static func outgoingSummary(direction: String, request: ACP.AnyRequest, replayPending: (String) -> Bool) -> String? {
        let object = request.params.objectValue
        let sessionId = object?["sessionId"]?.stringValue
        if request.method == subscribeMethod {
            var parts: [String] = []
            if let sessionId { parts.append(String(sessionId.prefix(8))) }
            if let after = object?["afterSeq"]?.intValue { parts.append("afterSeq \(after)") }
            let detail = parts.isEmpty ? "" : " [\(parts.joined(separator: ", "))]"
            return "\(direction) \(request.method)\(detail): payload omitted"
        }
        if let sessionId, replayPending(sessionId) {
            return "\(direction) \(request.method) [\(sessionId.prefix(8))]: payload omitted during history replay"
        }
        return nil
    }
}
