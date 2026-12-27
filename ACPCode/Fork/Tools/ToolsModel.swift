import SwiftUI
import ACPClient

/// Words, glyphs and tones for a tool's choice (simplify 4.2). The choice is Allow, Ask or Off. A routine's narrowing
/// uses the same three rules but keeps its own words elsewhere.
enum ProdToolCopy {
    /// Allow: the tool runs with no prompt. Ask: each call asks the owner. Off: the agent cannot see the tool.
    static func word(_ rule: ProdRule) -> String {
        switch rule {
        case .runs: return "Allow"
        case .asks: return "Ask"
        case .off: return "Off"
        }
    }

    static func glyph(_ rule: ProdRule) -> String {
        switch rule {
        case .runs: return "checkmark"
        case .asks: return "exclamationmark.circle"
        case .off: return "nosign"
        }
    }

    static func tone(_ rule: ProdRule) -> ForkTone {
        switch rule {
        case .runs: return .ok
        case .asks: return .approval
        case .off: return .neutral
        }
    }

    static func message(for error: Error) -> String {
        (error as? ProductivityError)?.message ?? "Something went wrong. Try again."
    }

    static func symbol(for server: ProdServer) -> String {
        switch server.name.lowercased() {
        case "mail": return "envelope"
        case "calendar": return "calendar"
        case "tasks": return "checkmark.circle"
        case "notes": return "doc.text"
        case "files": return "folder"
        default: return "puzzlepiece"
        }
    }
}

/// The three answers to the Allow question (simplify 4.2). Neither answer keeps the tool on Ask.
enum ToolAllowAnswer: Equatable, CaseIterable {
    case reads, undoable, neither
}

enum ToolAllowQuestion {
    static let question = "Does this tool only read, or can what it does be undone?"

    /// The choice an answer gives. "Neither" keeps Ask and records no reason.
    static func choice(for answer: ToolAllowAnswer) -> (rule: ProdRule, reason: ProdAllowReason?) {
        switch answer {
        case .reads: return (.runs, .reads)
        case .undoable: return (.runs, .undoable)
        case .neither: return (.asks, nil)
        }
    }

    static func title(for answer: ToolAllowAnswer) -> String {
        switch answer {
        case .reads: return "It only reads"
        case .undoable: return "It can be undone"
        case .neither: return "Neither: keep asking"
        }
    }
}

/// Names, titles, descriptions and schemas are text a server wrote. They are shown as plain text, with invisible and
/// reordering characters marked, so nothing in them can pass for the app's own words or hide what they say.
enum ToolText {
    static let lineLimit = 80

    /// A name or title: one line, and no longer than `lineLimit`.
    static func line(_ text: String) -> String {
        let joined = text.split(whereSeparator: \.isNewline).joined(separator: " ")
        let shown = ProposalReviewModel.visible(joined)
        return shown.count > lineLimit ? String(shown.prefix(lineLimit)) + "…" : shown
    }

    /// A description or schema: all of it, but blank lines cannot push the rest of the screen away.
    static func block(_ text: String) -> String {
        ProposalReviewModel.visible(text)
            .replacingOccurrences(of: "(?:[ \t\r]*\n){3,}", with: "\n\n", options: .regularExpression)
    }
}

/// A description starts short and opens with "More".
enum ToolDescriptionText {
    static let limit = 240
    static let lineLimit = 6

    /// The first `lineLimit` lines, up to `limit` characters, cut at a space where there is one, and whether anything
    /// was left out.
    static func shortened(_ text: String) -> (text: String, isCut: Bool) {
        let lines = text.split(separator: "\n", omittingEmptySubsequences: false)
        let head = lines.prefix(lineLimit).joined(separator: "\n")
        guard head.count > limit else {
            return lines.count > lineLimit ? (head + "…", true) : (text, false)
        }
        let prefix = head.prefix(limit)
        if let space = prefix.lastIndex(of: " "), space > prefix.startIndex {
            return (String(prefix[..<space]) + "…", true)
        }
        return (String(prefix) + "…", true)
    }
}

/// Search appears only for a long list of tools.
enum ToolsSearch {
    static let threshold = 10

    static func shows(toolCount: Int) -> Bool { toolCount > threshold }

    /// Matches the tool's title, name and description, ignoring case and surrounding space.
    static func matches(_ tool: ProdTool, query: String) -> Bool {
        let needle = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !needle.isEmpty else { return true }
        return [tool.title, tool.name, tool.definition].contains { $0.lowercased().contains(needle) }
    }
}

/// The list of MCP servers on the Tools screen (simplify 4.2). Settings and Productivity both show it.
@MainActor
final class ToolsModel: ObservableObject {
    static let intro = "Tools your gateway can use. Choose what each may do. A new tool asks until you review it."
    static let emptyText = "No servers on the gateway yet. Add one with Add server."
    static let footer = "Sign-in details never reach this phone or the agent."
    static let oldGatewayText = "This gateway is older than this app. Update the gateway to choose what tools may do here."

    private let service: any ToolsService
    @Published private(set) var servers: [ToolsServer] = []
    @Published private(set) var hasLoaded = false
    @Published private(set) var isLoading = false
    @Published private(set) var isOffline = false
    @Published var errorMessage: String?
    /// Why a server's switch for new sessions went back, by server id.
    @Published private(set) var switchFailures: [String: String] = [:]
    /// A switch on its way to the gateway, and one it has stored since the list was last read.
    @Published private var switching: [String: Bool] = [:]
    @Published private var switched: [String: Bool] = [:]

    init(service: any ToolsService) {
        self.service = service
        ProductivityChangeHub.shared.register(self)
    }

    func load() async {
        isLoading = true
        defer { isLoading = false }
        do {
            servers = try await service.toolsServers()
            switched = [:]
            isOffline = false
            errorMessage = nil
        } catch ProductivityError.offline {
            isOffline = true
        } catch {
            errorMessage = ProdToolCopy.message(for: error)
        }
        hasLoaded = true
    }

    /// Whether new sessions get the server, or nil when the gateway's list could not be read.
    func isOnForNewSessions(_ serverId: String) -> Bool? {
        guard let entry = servers.first(where: { $0.id == serverId })?.entry else { return nil }
        return switching[serverId] ?? switched[serverId] ?? entry.defaultEnabled
    }

    func isSwitching(_ serverId: String) -> Bool { switching[serverId] != nil }

    func setOnForNewSessions(_ on: Bool, serverId: String) async {
        guard switching[serverId] == nil else { return }
        switching[serverId] = on
        switchFailures[serverId] = nil
        defer { switching[serverId] = nil }
        do {
            switched[serverId] = try await service.setDefault(serverId: serverId, enabled: on)
        } catch {
            switchFailures[serverId] = ProdToolCopy.message(for: error)
        }
    }
}

extension ToolsModel: ProductivityChangeListener {
    var changeServerId: String? { nil }
    var watchedChanges: Set<GatewayProductivityChange> { [.rules] }

    func productivityChanged(_ changed: Set<GatewayProductivityChange>) async {
        await load()
    }
}

/// One server's tools (simplify 4.2): the choices the owner has made but not saved, and the save. The save runs
/// through the gate (Face ID) and sends what was on screen when it was asked, against the revision of that screen.
@MainActor
final class ToolServerModel: ObservableObject {
    /// Why a tool that sends or deletes cannot be allowed (simplify 4.2).
    static let stillAsksSentence = "Sends or deletes, so it cannot be allowed."
    static let staleMessage = "These tools changed on the gateway. Review them again before saving."

    static func droppedMessage(_ titles: [String]) -> String {
        "\(titles.joined(separator: ", ")) changed on the gateway. Your choice was not kept. Review it again."
    }

    private let service: any ToolsService
    private let gate: any ProductivityGate
    let serverId: String

    @Published private(set) var server: ProdServer?
    @Published private(set) var entry: GatewayMCPServer?
    @Published private(set) var loaded: [ProdTool] = []
    /// Choices made on this screen and not yet saved, by tool name.
    @Published private(set) var edits: [String: ProdTool] = [:]
    @Published var query = ""
    @Published private(set) var isSaving = false
    @Published private(set) var isLoading = false
    @Published var errorMessage: String?
    /// Counts reads, so a slow one cannot replace a newer one.
    private var readCount = 0

    init(service: any ToolsService, gate: any ProductivityGate, serverId: String) {
        self.service = service
        self.gate = gate
        self.serverId = serverId
        ProductivityChangeHub.shared.register(self)
    }

    /// The tools as they will be saved: the loaded ones with the owner's edits on top.
    var tools: [ProdTool] {
        loaded.map { edits[$0.name] ?? $0 }
    }

    var visibleTools: [ProdTool] {
        tools.filter { ToolsSearch.matches($0, query: query) }
    }

    /// Save is offered when a choice differs from the gateway's, or a tool is still new and waiting for a review.
    var canSave: Bool {
        !isSaving && (!edits.isEmpty || loaded.contains { $0.isNew && $0.rule != .off })
    }

    func isEdited(_ name: String) -> Bool { edits[name] != nil }

    /// Reads the server again. An unsaved choice stays only while its tool is as it was when the choice was made.
    func load() async {
        readCount += 1
        let read = readCount
        isLoading = true
        defer { isLoading = false }
        do {
            let all = try await service.toolsServers()
            guard read == readCount else { return }
            guard let found = all.first(where: { $0.id == serverId }) else {
                errorMessage = ProductivityError.notFound.message
                return
            }
            server = found.server
            entry = found.entry
            take(found.server.tools)
        } catch {
            guard read == readCount else { return }
            errorMessage = ProdToolCopy.message(for: error)
        }
    }

    private func take(_ fresh: [ProdTool]) {
        var kept: [String: ProdTool] = [:]
        var dropped: [String] = []
        for (name, edit) in edits {
            guard let before = loaded.first(where: { $0.name == name }), let now = fresh.first(where: { $0.name == name }),
                  before.schemaHash == now.schemaHash, before.rule == now.rule, before.isNew == now.isNew,
                  before.canAllow == now.canAllow else {
                dropped.append(ToolText.line(edit.title))
                continue
            }
            var next = now
            next.rule = edit.rule
            next.allowReason = edit.allowReason
            kept[name] = next
        }
        loaded = fresh
        edits = kept
        errorMessage = dropped.isEmpty ? nil : Self.droppedMessage(dropped.sorted())
    }

    /// Sets Off or Ask for a tool. Allow goes through `answerAllow`, because it needs the owner's reason.
    func choose(_ rule: ProdRule, for name: String) {
        guard !isSaving, rule != .runs, var next = tools.first(where: { $0.name == name }) else { return }
        next.rule = rule
        next.allowReason = nil
        store(next)
    }

    /// The owner answered the Allow question, asked about the definition with `shownHash`. A tool that changed since is
    /// not allowed, and a tool that cannot be allowed (it sends or deletes) keeps Ask.
    func answerAllow(_ answer: ToolAllowAnswer, for name: String, shownHash: String) {
        guard !isSaving, var next = tools.first(where: { $0.name == name }) else { return }
        guard next.schemaHash == shownHash else {
            errorMessage = Self.droppedMessage([ToolText.line(next.title)])
            return
        }
        let choice = ToolAllowQuestion.choice(for: answer)
        if choice.rule == .runs, !next.canAllow {
            next.rule = .asks
            next.allowReason = nil
        } else {
            next.rule = choice.rule
            next.allowReason = choice.reason
        }
        store(next)
    }

    /// Saves every edit. A failure keeps the edits on screen; a change on the gateway reads the tools again first.
    func save() async -> Bool {
        guard canSave, let server else { return false }
        // Fixed before Face ID: what is sent is what the owner saw, whatever is read while the sheet is up.
        let shown = tools
        isSaving = true
        defer { isSaving = false }
        guard await gate.confirm(reason: "Save tool choices for \(ToolText.line(server.name))") else { return false }
        do {
            try await service.saveRules(serverId: serverId, tools: shown)
            edits = [:]
            errorMessage = nil
            await load()
            return true
        } catch ProductivityError.staleVersion, ProductivityError.changed {
            await load()
            errorMessage = Self.staleMessage
            return false
        } catch {
            errorMessage = ProdToolCopy.message(for: error)
            return false
        }
    }

    private func store(_ tool: ProdTool) {
        if let original = loaded.first(where: { $0.name == tool.name }),
           original.rule == tool.rule, original.allowReason == tool.allowReason, !original.isNew {
            edits[tool.name] = nil
        } else {
            edits[tool.name] = tool
        }
        errorMessage = nil
    }
}

extension ToolServerModel: ProductivityChangeListener {
    var changeServerId: String? { nil }
    var watchedChanges: Set<GatewayProductivityChange> { [.rules] }
    var reloadsWhileHeld: Bool { true }

    func productivityChanged(_ changed: Set<GatewayProductivityChange>) async {
        await load()
    }
}
