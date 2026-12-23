import Foundation
import ACP
import ACPClient

/// What is known about the project an approval belongs to.
enum ApprovalProjectKind: Equatable {
    /// An ordinary project, or a server without projects.
    case ordinary
    /// The productivity workspace (D-138), or a kind this app does not know.
    case workspace
    /// A gateway project that could not be looked up.
    case unknown

    /// Judges `projectId` against the gateway's project list. A list with no workspace in it cannot hold one.
    static func of(projectId: String?, in projects: [GatewayProject]) -> ApprovalProjectKind {
        if let project = projects.first(where: { $0.id == projectId }) {
            return project.kind == nil || project.kind == "code" ? .ordinary : .workspace
        }
        let mayHoldWorkspace = projects.isEmpty || projects.contains { $0.kind != nil && $0.kind != "code" }
        return mayHoldWorkspace ? .unknown : .ordinary
    }
}

/// The arguments of one productivity tool approval (FR-56). The gateway sends the tool call as
/// `{title: "<server>: <tool>", rawInput: <arguments>, _meta: {"acpcode/tool": {server, tool, repeat}}}`.
/// An ordinary approval has no such `_meta`, so `from(toolCall:)` returns nil and it keeps its old look.
struct ProductivityToolApproval: Equatable {
    static let metaKey = "acpcode/tool"
    static let repeatNoticeText = "The assistant already asked for exactly this once."

    let server: String
    let tool: String
    /// How many times the assistant already asked for exactly these arguments.
    let repeatCount: Int
    /// Every argument, flattened: nested keys join with "." and list items are "[n]". Nothing is cut.
    let arguments: [ProdProposal.Argument]
    /// Set when this phone cannot show what would run. Allow stays off and this says why.
    let blockReason: String?
    /// True when an argument is a number: the phone may show it rounded.
    let hasNumbers: Bool
    /// The tool call's title, shown when the server or tool name is missing.
    let title: String

    /// The most arguments, and characters of names and values, this phone shows. More blocks Allow.
    static let maxRows = 500
    static let maxCharacters = 100_000

    static let numberNoticeText = "Numbers are shown as this phone read them and may be rounded here. The assistant's original value is what runs."

    /// From a tool call that carries the gateway's `_meta`: the `toolCall` of a stored approval, or of a
    /// `session/request_permission`. Use `review(toolCall:projectKind:)` to decide what may be answered plainly.
    static func from(toolCall: ACP.Value?) -> ProductivityToolApproval? {
        guard toolCall?["_meta"]?[metaKey]?.objectValue != nil else { return nil }
        return build(toolCall)
    }

    /// The review an approval needs before Allow, or nil for an ordinary approval. It fails closed: the
    /// gateway's `_meta` key in any shape, or the workspace project, never gives a title-only Allow.
    static func review(toolCall: ACP.Value?, projectKind: ApprovalProjectKind) -> ProductivityToolApproval? {
        if toolCall?["_meta"]?[metaKey] != nil { return build(toolCall) }
        switch projectKind {
        case .ordinary: return nil
        case .workspace: return build(toolCall)
        // Not looked up yet: whatever arguments there are get shown first.
        case .unknown: return toolCall?["rawInput"] == nil ? nil : build(toolCall)
        }
    }

    private static func build(_ toolCall: ACP.Value?) -> ProductivityToolApproval {
        let rawMeta = toolCall?["_meta"]?[metaKey]
        let meta = rawMeta?.objectValue
        let server = meta?["server"]?.stringValue ?? ""
        let tool = meta?["tool"]?.stringValue ?? ""
        let rawInput = toolCall?["rawInput"]
        let arguments = arguments(from: rawInput)

        var block: String?
        if rawMeta != nil, server.isEmpty || tool.isEmpty {
            block = "The gateway's description of this action is incomplete, so it cannot be allowed here."
        } else if rawInput == nil {
            block = "No arguments were received, so this phone cannot show what would run. It cannot be allowed here."
        } else if let number = unshowableNumber(rawInput) {
            block = "The number \(number) is too large to show exactly, so this cannot be allowed here."
        } else if arguments.count > maxRows || characterCount(arguments) > maxCharacters {
            block = "These arguments are too large to show in full (\(arguments.count) values), so this cannot be allowed here."
        }

        return ProductivityToolApproval(
            server: server,
            tool: tool,
            repeatCount: max(0, meta?["repeat"]?.intValue ?? 0),
            arguments: arguments,
            blockReason: block,
            hasNumbers: containsNumber(rawInput),
            title: toolCall?["title"]?.stringValue ?? "Unknown operation"
        )
    }

    /// The heading of the review sheet, with hidden characters shown.
    var heading: String {
        ProposalReviewModel.visible(server.isEmpty || tool.isEmpty ? title : "\(server): \(tool)")
    }

    /// Said when a name uses letters outside ASCII, which can look like other letters.
    var lookAlikeWarning: String? {
        let names = [server, tool] + arguments.map(\.key)
        return names.allSatisfy { $0.unicodeScalars.allSatisfy(\.isASCII) }
            ? nil : "A name here has letters that can look like other letters. Check it."
    }

    /// The arguments as shown: within the limits, hidden characters marked, and long values split into
    /// pieces so the screen can lay them out lazily.
    var displayPieces: [Piece] {
        var pieces: [Piece] = []
        var budget = Self.maxCharacters
        for (index, argument) in arguments.prefix(Self.maxRows).enumerated() where budget > 0 {
            let key = String(argument.key.prefix(budget))
            budget -= key.count
            let value = String(argument.value.prefix(max(0, budget)))
            budget -= value.count
            var rest = Substring(ProposalReviewModel.visible(value))
            var part = 0
            repeat {
                pieces.append(Piece(id: "\(index).\(part)",
                                    key: part == 0 ? ProposalReviewModel.visible(key) : nil,
                                    text: String(rest.prefix(1_000))))
                rest = rest.dropFirst(1_000)
                part += 1
            } while !rest.isEmpty
        }
        return pieces
    }

    struct Piece: Identifiable, Equatable {
        let id: String
        /// Nil for the later pieces of one value.
        let key: String?
        let text: String
    }

    private static func characterCount(_ arguments: [ProdProposal.Argument]) -> Int {
        arguments.reduce(0) { $0 + $1.key.count + $1.value.count }
    }

    private static func containsNumber(_ value: ACP.Value?) -> Bool {
        switch value {
        case .int, .double: return true
        case .array(let items): return items.contains { containsNumber($0) }
        case .object(let object): return object.values.contains { containsNumber($0) }
        default: return false
        }
    }

    /// A number decoded as floating point and at least 2^53 has already lost digits.
    private static func unshowableNumber(_ value: ACP.Value?) -> String? {
        switch value {
        case .double(let number): return !number.isFinite || abs(number) >= 9_007_199_254_740_992 ? String(number) : nil
        case .array(let items): return items.lazy.compactMap { unshowableNumber($0) }.first
        case .object(let object): return object.keys.sorted().lazy.compactMap { unshowableNumber(object[$0]) }.first
        default: return nil
        }
    }

    /// The notice shown when the assistant already asked for exactly these arguments.
    var repeatNotice: String? {
        repeatCount > 0 ? Self.repeatNoticeText : nil
    }

    /// The text that decides whether a re-rendered row has changed.
    var signatureText: String {
        "\(server)|\(tool)|\(repeatCount)|\(blockReason ?? "")|" + arguments.map { "\($0.key)=\($0.value)" }.joined(separator: "\u{1}")
    }

    // MARK: Flattening

    static func arguments(from rawInput: ACP.Value?) -> [ProdProposal.Argument] {
        guard let rawInput else { return [] }
        if let object = rawInput.objectValue {
            // Keys are sorted, because the decoded object does not keep the order the agent sent.
            return object.keys.sorted().flatMap { key in rows(object[key] ?? .null, path: segment(key)) }
        }
        return rows(rawInput, path: "input")
    }

    /// A key that would read as part of a path, or as nothing, is quoted.
    private static func segment(_ key: String) -> String {
        let plain = !key.isEmpty && !key.contains { ".[]\"".contains($0) }
            && key.first?.isWhitespace == false && key.last?.isWhitespace == false
        return plain ? key : "[\"\(key)\"]"
    }

    /// Text that would read as another kind of value, or hides spaces at its ends, is quoted and said to be text.
    private static func shown(_ text: String) -> String {
        if text.isEmpty { return "(empty)" }
        let looksLikeOther = ["null", "true", "false", "[]", "{}", "(empty)"].contains(text) || Double(text) != nil
        let padded = text.first?.isWhitespace == true || text.last?.isWhitespace == true
        return looksLikeOther || padded ? "\"\(text)\" (text)" : text
    }

    private static func rows(_ value: ACP.Value, path: String) -> [ProdProposal.Argument] {
        switch value {
        case .object(let object):
            if object.isEmpty { return [ProdProposal.Argument(key: path, value: "{}")] }
            return object.keys.sorted().flatMap { key in rows(object[key] ?? .null, path: "\(path).\(segment(key))") }
        case .array(let items):
            if items.isEmpty { return [ProdProposal.Argument(key: path, value: "[]")] }
            return items.enumerated().flatMap { index, item in rows(item, path: "\(path)[\(index)]") }
        case .string(let text):
            return [ProdProposal.Argument(key: path, value: shown(text))]
        case .int(let number):
            return [ProdProposal.Argument(key: path, value: String(number))]
        case .double(let number):
            return [ProdProposal.Argument(key: path, value: String(number))]
        case .bool(let flag):
            return [ProdProposal.Argument(key: path, value: flag ? "true" : "false")]
        case .null:
            return [ProdProposal.Argument(key: path, value: "null")]
        }
    }
}

/// When the Allow button may be tapped (FR-56). For a productivity approval, Allow stays off until the end of
/// the arguments has appeared on screen, and for good when they cannot be shown. Reject is never held, and an
/// ordinary approval is never held.
struct ProductivityApprovalGate: Equatable {
    let reviewRequired: Bool
    let blocked: Bool
    private(set) var argumentsShown: Bool

    init(reviewRequired: Bool, argumentsShown: Bool = false, blocked: Bool = false) {
        self.reviewRequired = reviewRequired
        self.argumentsShown = argumentsShown
        self.blocked = blocked
    }

    mutating func argumentsAppeared() {
        argumentsShown = true
    }

    func isEnabled(allowOption: Bool) -> Bool {
        !allowOption || (!blocked && (!reviewRequired || argumentsShown))
    }
}
