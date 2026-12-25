import Foundation
import ACPClient

/// Logic for the Tool rules screen (plan 6.7). Nothing is saved until `save()` gets a `true` from the gate.
/// The gate is an app control; the gateway cannot see Face ID.
@MainActor
final class ToolRulesModel: ObservableObject {
    struct Row: Identifiable, Equatable {
        let name: String
        let title: String
        let toolClass: ProdToolClass
        let rule: ProdRule
        /// "New" or "Changed" for a tool the owner has not reviewed yet, else nil.
        let review: String?
        let definition: String
        let schema: String
        let reversible: Bool
        let reportsReversible: Bool
        var id: String { name }
    }

    /// Shown beside Runs when a tool is not marked as undoable.
    static let notReversibleReason = "Not marked as reversible"
    static let alwaysAsksReason = "Always asks"


    /// Search appears above this many tools (plan 6.7).
    static let searchThreshold = 20
    static let footer = "The gateway applies these rules. The agent can't see tools that are off, and can't change this list. A routine can be stricter, never looser."
    static let addedLaterTitle = "Tools added later"
    static let addedLaterDetail = "Stay off until you review them"

    @Published private(set) var serverName = ""
    @Published private(set) var serverFound = true
    @Published private(set) var isLoading = false
    /// True once a load succeeded. The view loads once, so coming back keeps unsaved changes.
    @Published private(set) var hasLoaded = false
    @Published private(set) var isSaving = false
    @Published private(set) var errorMessage: String?
    @Published private(set) var draftRules: [String: ProdRule] = [:]
    @Published private(set) var draftClasses: [String: ProdToolClass] = [:]
    @Published private(set) var draftReversible: [String: Bool] = [:]
    @Published var searchText = ""

    let serverId: String
    private(set) var tools: [ProdTool] = []
    private var initialRules: [String: ProdRule] = [:]
    private var initialClasses: [String: ProdToolClass] = [:]
    private var initialReversible: [String: Bool] = [:]
    private let service: any ProductivityService
    private let gate: any ProductivityGate
    private var loadCount = 0

    init(service: any ProductivityService, serverId: String, gate: any ProductivityGate) {
        self.service = service
        self.serverId = serverId
        self.gate = gate
        ProductivityChangeHub.shared.register(self)
    }

    var hasUnsavedChanges: Bool {
        draftRules != initialRules || draftClasses != initialClasses || draftReversible != initialReversible
    }

    /// Save is also offered when a tool waits for review, or the screen shows a rule the gateway does not hold,
    /// so new tools can be accepted as Off without another change.
    var canSave: Bool {
        !isSaving && (hasUnsavedChanges || tools.contains { $0.isNew || $0.isChanged || rule($0.name) != $0.rule })
    }

    var showsSearch: Bool {
        tools.count > ToolRulesModel.searchThreshold
    }

    /// `keepingEdits` drops the answer when an edit or a save started while it was on its way.
    func load(keepingEdits: Bool = false) async {
        loadCount += 1
        let current = loadCount
        isLoading = true
        defer { if current == loadCount { isLoading = false } }
        do {
            let servers = try await service.servers()
            guard current == loadCount else { return }
            if keepingEdits, hasUnsavedChanges || isSaving { return }
            guard let server = servers.first(where: { $0.id == serverId }) else {
                serverFound = false
                errorMessage = ProdToolCopy.message(for: ProductivityError.notFound)
                return
            }
            serverFound = true
            serverName = server.name
            adopt(server.tools)
            errorMessage = nil
            hasLoaded = true
        } catch {
            guard current == loadCount, !(error is CancellationError) else { return }
            errorMessage = ProdToolCopy.message(for: error)
        }
    }

    private func adopt(_ loaded: [ProdTool]) {
        tools = loaded
        var rules: [String: ProdRule] = [:]
        var classes: [String: ProdToolClass] = [:]
        var reversible: [String: Bool] = [:]
        for tool in loaded {
            classes[tool.name] = tool.toolClass
            reversible[tool.name] = tool.reversible
            // New and changed tools stay Off until the owner saves them (plan 6.7).
            var rule: ProdRule = (tool.isNew || tool.isChanged) ? .off : tool.rule
            if tool.toolClass == .send, rule == .runs { rule = .asks }
            // A gateway that reports the flag holds Runs to it, so a stored Runs on a tool not marked undoable shows as Asks.
            if tool.reportsReversible, !tool.reversible, rule == .runs { rule = .asks }
            rules[tool.name] = rule
        }
        initialRules = rules
        initialClasses = classes
        initialReversible = reversible
        draftRules = rules
        draftClasses = classes
        draftReversible = reversible
    }

    func reversible(_ name: String) -> Bool {
        draftReversible[name] ?? false
    }

    func reportsReversible(_ name: String) -> Bool {
        tools.first { $0.name == name }?.reportsReversible ?? false
    }

    /// Runs is possible only for a tool that is not a sending tool, and, on a gateway that reports the flag, only
    /// for a tool marked as undoable.
    func canRun(_ name: String) -> Bool {
        !isSendLike(name) && (!reportsReversible(name) || reversible(name))
    }

    func toolClass(_ name: String) -> ProdToolClass {
        draftClasses[name] ?? .change
    }

    func rule(_ name: String) -> ProdRule {
        draftRules[name] ?? .off
    }

    /// A tool that sends or deletes can never be Runs (plan Q-1, D-140). The name is a second check,
    /// so a class moved by mistake does not make a sending tool runnable.
    func isSendLike(_ name: String) -> Bool {
        if toolClass(name) == .send { return true }
        let lower = name.lowercased()
        return ["send", "delete", "forward", "trash"].contains { lower.contains($0) }
    }

    func allowedRules(_ name: String) -> [ProdRule] {
        canRun(name) ? ProdRule.allCases : [.asks, .off]
    }

    /// The reason a rule cannot be picked for a tool, or nil when it can.
    func disabledReason(_ name: String, _ rule: ProdRule) -> String? {
        guard rule == .runs else { return nil }
        if isSendLike(name) { return ToolRulesModel.alwaysAsksReason }
        if !canRun(name) { return ToolRulesModel.notReversibleReason }
        return nil
    }

    /// Marks a tool as undoable or not, for the draft. Turning it off drops Runs to Asks, because Runs needs it.
    /// Nothing is sent until Save, which asks for Face ID. Turning it on needs the same review as a rule.
    @discardableResult
    func setReversible(_ on: Bool, for name: String) -> Bool {
        guard !isSaving, draftRules[name] != nil, reportsReversible(name) else { return false }
        draftReversible[name] = on
        if !on, rule(name) == .runs { draftRules[name] = .asks }
        return true
    }

    @discardableResult
    func setRule(_ rule: ProdRule, for name: String) -> Bool {
        guard !isSaving, draftRules[name] != nil, allowedRules(name).contains(rule) else { return false }
        draftRules[name] = rule
        return true
    }

    /// Moves a tool between Reads and Changes. A sending tool stays in Changes.
    @discardableResult
    func moveTool(_ name: String) -> Bool {
        guard !isSaving, !isSendLike(name), let current = draftClasses[name] else { return false }
        draftClasses[name] = current == .read ? .change : .read
        // A class change clears the undo mark, as the gateway does. On a gateway that reports the mark, Runs then
        // needs a new one, so Runs drops to Asks.
        draftReversible[name] = false
        if reportsReversible(name), rule(name) == .runs { draftRules[name] = .asks }
        return true
    }

    private func displayTitle(_ tool: ProdTool) -> String {
        tool.title.isEmpty ? tool.name.replacingOccurrences(of: "_", with: " ") : tool.title
    }

    private func rows(searched: Bool = true, _ include: (ProdTool) -> Bool) -> [Row] {
        let query = !searched ? "" : searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return tools
            .filter(include)
            .filter { tool in
                query.isEmpty
                    || displayTitle(tool).lowercased().contains(query)
                    || tool.name.lowercased().contains(query)
            }
            .map { tool in
                Row(name: tool.name,
                    title: displayTitle(tool),
                    toolClass: toolClass(tool.name),
                    rule: rule(tool.name),
                    review: tool.isNew ? "New" : (tool.isChanged ? "Changed" : nil),
                    definition: tool.definition,
                    schema: tool.schema,
                    reversible: reversible(tool.name),
                    reportsReversible: tool.reportsReversible)
            }
    }

    var reviewRows: [Row] {
        // Save accepts these, so a search never hides them.
        rows(searched: false) { $0.isNew || $0.isChanged }
    }

    var readRows: [Row] {
        rows { !($0.isNew || $0.isChanged) && toolClass($0.name) == .read }
    }

    var changeRows: [Row] {
        rows { !($0.isNew || $0.isChanged) && toolClass($0.name) != .read }
    }

    /// Saves the draft after the gate confirms. Returns true only when the gateway accepted it.
    func save() async -> Bool {
        guard canSave else { return false }
        isSaving = true
        defer { isSaving = false }
        // Taken before the gate, so what is saved is what was on screen when Save was tapped.
        let updated = tools.map { tool -> ProdTool in
            var copy = tool
            copy.toolClass = toolClass(tool.name)
            copy.reversible = reversible(tool.name)
            let picked = rule(tool.name)
            copy.rule = (!canRun(tool.name) && picked == .runs) ? .asks : picked
            return copy
        }
        guard await gate.confirm(reason: "Save tool rules for \(serverName)") else {
            errorMessage = "Face ID didn't confirm. Nothing was saved."
            return false
        }
        do {
            try await service.saveRules(serverId: serverId, tools: updated)
        } catch {
            errorMessage = ProdToolCopy.message(for: error)
            return false
        }
        errorMessage = nil
        await load()
        return true
    }
}


// MARK: - Gateway change notices (`_acpcode/productivity/changed`)

extension ToolRulesModel: ProductivityChangeListener {
    // `serverId` here is the MCP server's id, not the app's saved server, so this listener is not bound to one.
    var changeServerId: String? { nil }
    var reloadsWhileHeld: Bool { true } // the rules screen is the one that holds
    var watchedChanges: Set<GatewayProductivityChange> { [.rules] }

    func productivityChanged(_ changed: Set<GatewayProductivityChange>) async {
        guard !hasUnsavedChanges, !isSaving else { return } // never discard an edit
        await load(keepingEdits: true)
    }
}
