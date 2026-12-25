import Foundation

/// What the send log may show. ACPClient logs every outgoing message in full, and the app's logger prints
/// it, so a message whose params carry a secret is logged by its method name only (D-105: a token is
/// never logged).
public enum ACPLogRedaction {
    /// Methods whose params hold a secret or a person's prompt text. A Shortcut's prompt (`sessions/create`,
    /// `sessions/prompt`) is private to the person, so it is logged by method name only, as a token is.
    public static let secretMethods: [String] = [
        "_acpcode/git/credentials/set",
        "_acpcode/mcp/servers/put",
        "_acpcode/sessions/create",
        "_acpcode/sessions/prompt",
    ]

    /// A session request carries the phone's own MCP servers, whose header and variable values are secret.
    static let sessionMethods = ["session/new", "session/load", "session/resume"]

    /// The text to log for one outgoing message. JSON may escape the slashes of a method name, so both
    /// forms are checked.
    public static func redactedForLog(_ text: String) -> String {
        let hasPairs = text.contains("\"headers\":[{") || text.contains("\"env\":[{")
        for method in secretMethods + (hasPairs ? sessionMethods : []) {
            let escaped = method.replacingOccurrences(of: "/", with: "\\/")
            if text.contains("\"\(method)\"") || text.contains("\"\(escaped)\"") {
                return "<\(method) message, params not logged>"
            }
        }
        return text
    }
}
