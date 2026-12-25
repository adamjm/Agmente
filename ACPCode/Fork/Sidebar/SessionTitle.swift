import Foundation

// One rule for a session's title outside a gateway (plan 27.2, item 2). A gateway session takes its title from
// the gateway (D-127), which uses the same first-line rule on the server.

enum SessionTitle {
    /// The most characters a title keeps from a first prompt (D-127).
    static let maxLength = 50

    /// The title of an untitled session with no time: "New chat".
    static let untitled = "New chat"

    /// The title from a session's first prompt: its first non-empty line, trimmed, and cut to `maxLength`
    /// characters with an ellipsis. nil when the prompt has no text.
    static func fromFirstPrompt(_ text: String) -> String? {
        for line in text.split(whereSeparator: \.isNewline) {
            let trimmed = line.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty else { continue }
            return trimmed.count > maxLength ? String(trimmed.prefix(maxLength)) + "…" : trimmed
        }
        return nil
    }

    /// The title of a session with none, from the first prompt in its stored chat (the first user message).
    /// nil when the chat holds no prompt with text.
    static func fromStoredChat(_ messages: [StoredMessageInfo]) -> String? {
        guard let first = messages.first(where: { $0.role == "user" }) else { return nil }
        return fromFirstPrompt(first.content)
    }

    /// The title a row shows. The session's own title when it has one. Otherwise "New chat" with the time the
    /// session started, so two untitled rows can be told apart.
    static func display(_ title: String?, startedAt: Date?) -> String {
        let trimmed = title?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if !trimmed.isEmpty { return trimmed }
        guard let startedAt else { return untitled }
        return "\(untitled), \(startedAt.formatted(date: .omitted, time: .shortened))"
    }
}
