import Foundation
import ACP

// `_acpcode/productivity/changed {what}` (gateway productivity_changed.go): the productivity state of the gateway
// changed, and the app should read again what it shows. It carries no content. Kinds the app does not know are
// ignored, so a newer gateway cannot break an older app.

/// One kind of productivity change.
public enum GatewayProductivityChange: String, CaseIterable, Equatable, Hashable, Sendable {
    /// Calendar events, tasks and the sources' state (Today, Upcoming, Tasks).
    case items
    /// Proposals waiting for a decision (Approvals, Today).
    case proposals
    /// Routine definitions and their state (Routines).
    case routines
    /// Tool rules (Tools and rules).
    case rules

    public static let method = "_acpcode/productivity/changed"

    /// Reads the `what` member. Anything else, or a missing or non-string value, is nil.
    public static func parse(_ params: ACP.Value?) -> GatewayProductivityChange? {
        guard let what = params?.objectValue?["what"]?.stringValue else { return nil }
        return GatewayProductivityChange(rawValue: what)
    }
}
