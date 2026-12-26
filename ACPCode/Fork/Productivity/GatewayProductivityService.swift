import Foundation
import ACP
import ACPClient

/// The productivity screens over the live gateway (plan 11.6, 11.7, 12.7; D-138 to D-149).
///
/// Rules this service keeps:
/// - Approve sends the hash of the proposal the person was shown, and only that. `executing` is never reported as sent.
/// - A rule save sends the revision and the schema hash from the last rules read, so the gateway saves what was shown.
/// - A send tool can never be saved as `runs`. The gateway refuses it too.
/// - Nothing is approved, discarded or edited on a connection other than the one the item was shown from.
/// - A proposal whose whole action cannot be shown here carries a `blockReason`, and approval is off for it.
///
/// Routines are in `GatewayProductivityService+Routines.swift`; their values are mapped by `GatewayRoutineMapping`.
/// Today, upcoming and tasks are in `GatewayAgendaMapping`.
@MainActor
final class GatewayProductivityService: ProductivityService {
    /// What a new session in the workspace needs. The caller builds the session; the MCP ids are the gateway's
    /// entries only, never phone entries (D-142).
    struct StartRequest: Equatable {
        let cwd: String
        let mcpIDs: [String]
        let runner: String
    }

    /// The rules of one server as the owner last read them, by tool name.
    private struct ShownRules {
        var revision: Int
        var tools: [String: GatewayRuleTool]
    }

    /// List rows never carry arguments (only `get` does), so the inbox does not repeat this text for them.
    static let argumentsMissingText = "Its arguments are no longer kept, so this cannot be approved here."
    static let rehearsalText = "A rehearsal cannot be approved. Nothing runs from it."
    static let sendCannotRunText = "A tool that sends can only ask, never run."
    /// `productivity/act` refused a task write for a tool that is not marked as undoable.
    static let irreversibleActText = "Mark this tool as reversible on your Mac or in Tools to use it."

    let workspace: GatewayWorkspace
    /// False once the app is on another connection than the one these screens were made for.
    private let isCurrent: () -> Bool
    private let startSessionCall: (StartRequest) async throws -> String
    private var shownRules: [String: ShownRules] = [:]
    /// How long a run is polled between reads. Tests shorten it.
    var runPollNanoseconds: UInt64 = 2_000_000_000
    /// The saved server this service was made for.
    let draftScope: String

    init(
        workspace: GatewayWorkspace,
        scope: String = "",
        isCurrent: @escaping () -> Bool,
        startSession: @escaping (StartRequest) async throws -> String
    ) {
        self.workspace = workspace
        self.draftScope = scope
        self.isCurrent = isCurrent
        self.startSessionCall = startSession
    }

    // MARK: Proposals

    func pendingProposals() async throws -> [ProdProposal] {
        let rows = try await gateway { try await self.workspace.proposals(state: .pending) }
        var out: [ProdProposal] = []
        for (index, row) in rows.enumerated() {
            var proposal = Self.prodProposal(row)
            // List rows carry no arguments, so calls to one tool all look alike. Read the first few in full.
            if index < Self.inboxDetailLimit, row.args == nil, !row.rehearsal,
               let full = try? await gateway({ try await self.workspace.proposal(id: row.id) }) {
                // The arguments come from `full`; the note never stands in for them (TodayRows.argumentPreview).
                proposal = Self.reviewed(full)
            }
            out.append(proposal)
        }
        return out
    }

    private static let inboxDetailLimit = 20

    /// The assistant's note in a gateway summary: the text after "Assistant's note: ". A summary without that prefix
    /// is not a note, so it is "" and is never shown as one.
    static func noteText(_ attributed: String) -> String {
        let prefix = "Assistant's note: "
        guard attributed.hasPrefix(prefix) else { return "" }
        return String(attributed.dropFirst(prefix.count))
    }

    func proposal(id: String) async throws -> ProdProposal {
        let row = try await gateway { try await self.workspace.proposal(id: id) }
        return Self.reviewed(row)
    }

    /// One proposal as the review screen may approve it: also blocked when a number cannot be shown as it is.
    static func reviewed(_ row: GatewayProposal) -> ProdProposal {
        var proposal = prodProposal(row)
        if proposal.blockReason == nil, inexactNumbers(row) {
            proposal.blockReason = "This phone cannot show these numbers exactly, so this cannot be approved here."
        }
        return proposal
    }

    func approve(id: String, argsHash: String) async throws -> ProdProposal.State {
        try requireCurrent()
        let results = try await gateway {
            try await self.workspace.approve([GatewayProposalApproval(id: id, argsHash: argsHash)])
        }
        guard let result = results.first(where: { $0.id == id }) else {
            throw ProductivityError.refused("The gateway gave no answer for this. Reload and check it before trying again.")
        }
        return try Self.outcome(of: result)
    }

    func discard(id: String) async throws {
        try requireCurrent()
        let results = try await gateway { try await self.workspace.discard(ids: [id]) }
        guard let result = results.first(where: { $0.id == id }) else {
            throw ProductivityError.refused("The gateway gave no answer for this. Reload and check it before trying again.")
        }
        if result.state == .discarded { return }
        throw Self.reasonError(result.reason)
    }

    func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal {
        try requireCurrent()
        let current = try await gateway { try await self.workspace.proposal(id: id) }
        guard let original = current.args?.objectValue else {
            throw ProductivityError.refused("Its arguments are no longer kept, so it cannot be edited here.")
        }
        if Self.inexactNumbers(current) {
            throw ProductivityError.refused("This phone cannot read these numbers exactly, so it cannot edit them. Nothing was saved.")
        }
        let args = try Self.editedArguments(original: original, edited: arguments)
        let saved = try await gateway { try await self.workspace.edit(id: id, argsHash: argsHash, args: args) }
        return Self.reviewed(saved)
    }

    // MARK: Tool rules

    func servers() async throws -> [ProdServer] {
        let listed = try await gateway { try await self.workspace.rulesServers() }
        var out: [ProdServer] = []
        for server in listed {
            let ruleSet = try await gateway { try await self.workspace.rules(serverId: server.id) }
            shownRules[server.id] = ShownRules(
                revision: ruleSet.revision,
                tools: Dictionary(ruleSet.tools.map { ($0.name, $0) }, uniquingKeysWith: { first, _ in first })
            )
            let offline = server.state == .offline
            out.append(ProdServer(
                id: server.id,
                name: server.name.isEmpty ? server.id : server.name,
                isReachable: !offline,
                unreachableSince: offline ? server.since.flatMap(Self.date) : nil,
                tools: ruleSet.tools.map { Self.prodTool($0, revision: ruleSet.revision) },
                usedByRoutines: server.usedBy.map { $0.name.isEmpty ? $0.routineId : $0.name },
                signInHelp: server.signInHelp
            ))
        }
        return out
    }

    func saveRules(serverId: String, tools: [ProdTool]) async throws {
        try requireCurrent()
        guard let shown = shownRules[serverId] else { throw ProductivityError.staleVersion }
        var changes: [GatewayRuleChange] = []
        for tool in tools {
            // Another screen may have read the rules again since this one did. Only what is on screen is saved.
            guard let read = shown.tools[tool.name], tool.revision == shown.revision, tool.schemaHash == read.schemaHash
            else { throw ProductivityError.staleVersion }
            if tool.toolClass == .send && tool.rule == .runs {
                throw ProductivityError.refused(Self.sendCannotRunText)
            }
            // A gateway that reports the flag does not run a tool that is not marked as undoable.
            if read.reportsReversible, tool.rule == .runs, !tool.reversible {
                throw ProductivityError.refused(GatewayProductivityError.irreversibleRuns.message)
            }
            let rule = Self.gatewayRule(tool.rule)
            let toolClass = GatewayToolClass(rawValue: tool.toolClass.rawValue) ?? .send
            let ruleChanged = rule != read.rule
            let classChanged = toolClass != read.toolClass
            // A new or changed tool is marked reviewed even when it stays Off.
            let review = read.isNew || read.isChanged
            // Marking a tool undoable needs the same review as a rule (the gateway wants the hash).
            let reportsFlag = read.reportsReversible
            let undoableChanged = reportsFlag && tool.reversible != read.reversible
            guard ruleChanged || classChanged || review || undoableChanged else { continue }
            // The mark is sent only when the person changed it, so what this screen read earlier never turns one on.
            // A class change clears it at the gateway, so it is stated then too.
            let flag: Bool? = reportsFlag && (undoableChanged || classChanged) ? tool.reversible : nil
            changes.append(GatewayRuleChange(
                name: tool.name,
                rule: rule,
                toolClass: classChanged ? toolClass : nil,
                reviewedHash: rule == .off && !review && flag != true ? nil : read.schemaHash,
                reversible: flag
            ))
        }
        guard !changes.isEmpty else { return }

        let revision = try await gateway {
            try await self.workspace.setRules(serverId: serverId, revision: shown.revision, tools: changes)
        }
        var updated = shown
        updated.revision = revision
        for change in changes {
            guard let old = updated.tools[change.name] else { continue }
            updated.tools[change.name] = GatewayRuleTool(
                name: old.name, title: old.title, description: old.description, inputSchema: old.inputSchema,
                schemaHash: old.schemaHash, toolClass: change.toolClass ?? old.toolClass, rule: change.rule,
                isReviewed: true, isChanged: false, isNew: false,
                reversible: change.reversible ?? old.reversible, reportsReversible: old.reportsReversible
            )
        }
        shownRules[serverId] = updated
    }

    // MARK: Sessions

    func startSession(serverIds: [String], shell: Bool) async throws -> String {
        try await startSession(serverIds: serverIds, shell: shell, runner: nil)
    }

    /// Starts the workspace session on `runner` (a gateway runner with `productivity` set), or on the workspace
    /// default when nil (D-164). A choice the gateway refuses comes back as its text.
    func startSession(serverIds: [String], shell: Bool, runner chosen: String?) async throws -> String {
        try requireCurrent()
        let info = try await gateway { try await self.workspace.info() }
        guard !info.workspacePath.isEmpty else {
            throw ProductivityError.refused("The gateway has no workspace folder yet.")
        }
        let runner = try Self.runner(chosen: chosen, shell: shell, standard: info.runner, shellRunner: info.shellRunner)
        do {
            return try await startSessionCall(StartRequest(cwd: info.workspacePath, mcpIDs: serverIds, runner: runner))
        } catch let known as ProductivityError {
            throw known
        } catch {
            throw ProductivityError.refused("The session did not start. Try again.")
        }
    }

    static let promptUnknownText = "No answer came back. Your message may have been sent. Look for the session before you send it again."

    func sendPrompt(sessionId: String, text: String) async throws {
        try requireCurrent()
        do {
            try await workspace.sendPrompt(sessionId: sessionId, text: text)
        } catch let error as GatewayError where error.isSessionBusy {
            // The session is new, so only an earlier send of this text can be running in it.
            return
        } catch let error as GatewayError {
            if case .rpc = error { throw ProductivityError.refused("Your message wasn't sent. \(error.message)") }
            throw ProductivityError.refused(Self.promptUnknownText)
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            throw ProductivityError.refused(Self.promptUnknownText)
        }
    }

    /// The runner of a session. Only the shell switch gives a session shell commands, never the agent menu, because
    /// the switch is what the person confirmed.
    static func runner(chosen: String?, shell: Bool, standard: String, shellRunner: String) throws -> String {
        guard shell else {
            guard chosen == nil || chosen != shellRunner else {
                throw ProductivityError.refused("Turn on shell commands to use this agent.")
            }
            return chosen ?? standard
        }
        guard !shellRunner.isEmpty else {
            throw ProductivityError.refused("Shell commands are not set up on this gateway.")
        }
        guard chosen == nil || chosen == standard || chosen == shellRunner else {
            throw ProductivityError.refused("This agent has no shell commands here. Turn them off, or choose another agent.")
        }
        return shellRunner
    }

    /// The gateway's standard runner and its runner with shell commands ("" when there is none).
    func workspaceRunners() async throws -> (standard: String, shell: String) {
        try requireCurrent()
        let info = try await gateway { try await self.workspace.info() }
        return (info.runner, info.shellRunner)
    }

    // MARK: Agenda (Today, Upcoming, Tasks)

    func today() async throws -> ProdToday {
        let answer = try await agendaRead { try await self.workspace.agendaToday() }
        ProdFormat.adopt(GatewayAgendaMapping.zone(answer.timezone))
        return GatewayAgendaMapping.today(answer, now: Date())
    }

    func upcoming() async throws -> [ProdDay] {
        let answer = try await agendaRead { try await self.workspace.agendaUpcoming() }
        ProdFormat.adopt(GatewayAgendaMapping.zone(answer.timezone))
        return GatewayAgendaMapping.upcoming(answer, now: Date())
    }

    func upcomingAndPlanning() async throws -> (days: [ProdDay], planning: [ProdPlanItem]) {
        let answer = try await agendaRead { try await self.workspace.agendaUpcoming() }
        ProdFormat.adopt(GatewayAgendaMapping.zone(answer.timezone))
        let zone = GatewayAgendaMapping.zone(answer.timezone)
        return (GatewayAgendaMapping.upcoming(answer, now: Date()),
                GatewayAgendaMapping.planning(answer.worthPlanning, zone: zone))
    }

    /// Starts the planning session for one task (`productivity/plan`). A session made without its prompt is
    /// `planPromptNotSent`, with the session to open. A refusal for speed is `too_soon`, in plain words.
    func planTask(serverId: String, itemId: String) async throws -> String {
        try requireCurrent()
        do {
            let sessionId = try await workspace.planTask(serverId: serverId, itemId: itemId)
            try requireSameAfterPlan()
            return sessionId
        } catch GatewayProductivityError.promptNotSent(let sessionId) {
            try requireSameAfterPlan()
            throw ProductivityError.planPromptNotSent(sessionId)
        } catch GatewayProductivityError.tooSoon {
            throw ProductivityError.refused(GatewayProductivityError.tooSoon.message)
        } catch let error as GatewayProductivityError {
            throw Self.productivityError(error)
        } catch let error as ProductivityError {
            throw error
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            throw ProductivityError.refused(Self.planUnknownText)
        }
    }

    static let planUnknownText = "No answer came back. A planning session may have started. Check your sessions."

    /// A session id from another gateway must not be opened on the one now selected.
    private func requireSameAfterPlan() throws {
        guard isCurrent() else {
            throw ProductivityError.refused("The connection changed. A planning session was started on the other gateway.")
        }
    }

    func tasks() async throws -> [ProdTask] {
        let answer = try await agendaRead { try await self.workspace.agendaTasks() }
        ProdFormat.adopt(GatewayAgendaMapping.zone(answer.timezone))
        return GatewayAgendaMapping.tasks(answer, now: Date())
    }

    /// Asks the gateway to read the servers now. A refusal (`too_soon`) or a lost connection is left to the read
    /// that follows, which shows what the gateway has.
    func refresh() async {
        _ = try? await workspace.agendaRefresh()
    }

    func addTask(title: String, clientId: UUID) async throws -> ProdTask {
        // Nothing is sent, so a queued task waits instead of being marked as refused.
        guard isCurrent() else { throw ProductivityError.offline }
        let item = try await agendaWrite(verb: "Adding tasks") {
            try await self.workspace.addTask(title: title, due: nil, clientId: clientId.uuidString)
        }
        var task = GatewayAgendaMapping.task(item, section: .today, zone: ProdFormat.timeZone, now: Date())
        // The gateway does not know the new task's id yet (it sends ""), so it cannot be completed as a row.
        if item.id.isEmpty { task.id = "" }
        return task
    }

    func completeTask(id: String) async throws {
        try requireCurrent()
        // The id is "serverId/itemId"; a server id is 32 hex digits, so the first slash ends it.
        guard let slash = id.firstIndex(of: "/") else {
            throw ProductivityError.refused("This task can't be completed here.")
        }
        let serverId = String(id[..<slash])
        let itemId = String(id[id.index(after: slash)...])
        guard !serverId.isEmpty, !itemId.isEmpty else {
            throw ProductivityError.refused("This task can't be completed here.")
        }
        _ = try await agendaWrite(verb: "Completing tasks") {
            try await self.workspace.completeTask(serverId: serverId, itemId: itemId)
        }
    }

    /// An agenda read. The gateway's own error text is never shown.
    private func agendaRead<T>(_ body: () async throws -> T) async throws -> T {
        do {
            return try await body()
        } catch GatewayProductivityError.rpc, GatewayProductivityError.invalidResponse {
            throw ProductivityError.refused("Your Mac couldn't read this. Try again.")
        } catch {
            return try await gateway { () async throws -> T in throw error }
        }
    }

    /// A task write. Each `data.reason` gets plain words; the gateway's and the tool's text are never shown.
    private func agendaWrite<T>(verb: String, _ body: () async throws -> T) async throws -> T {
        let unconfirmed = "Your Mac couldn't confirm this. Check your tasks before trying again."
        do {
            return try await body()
        } catch GatewayProductivityError.rpc(_, _, let reason) {
            switch reason {
            case "rule_off": throw ProductivityError.refused("\(verb) is turned off on your Mac.")
            case "no_mapping": throw ProductivityError.refused("Tasks are not set up on your Mac.")
            case "server_offline": throw ProductivityError.serverUnreachable
            case "not_sent": throw ProductivityError.notSent
            case "in_progress": throw ProductivityError.inProgress
            case "unknown_item": throw ProductivityError.notFound
            case "irreversible": throw ProductivityError.refused(Self.irreversibleActText)
            case "tool_error": throw ProductivityError.refused("The task service said it could not do this.")
            default: throw ProductivityError.refused(unconfirmed)
            }
        } catch GatewayProductivityError.invalidResponse {
            // The call was made and its answer cannot be read, so the outcome is not known.
            throw ProductivityError.unconfirmed
        } catch {
            return try await gateway { () async throws -> T in throw error }
        }
    }

    // MARK: Helpers

    /// Refuses a change made from a connection that is no longer the one shown.
    func requireCurrent() throws {
        guard isCurrent() else {
            throw ProductivityError.refused("The connection to this gateway changed. Nothing was sent. Open the item again.")
        }
    }

    /// Runs one gateway call and maps the gateway's refusals to the screens' errors. Other errors pass through.
    private func gateway<T>(_ body: () async throws -> T) async throws -> T {
        do {
            return try await body()
        } catch let error as GatewayProductivityError {
            throw Self.productivityError(error)
        } catch let error as ProductivityError {
            throw error
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            // Anything else comes from the connection itself (a socket that closed or never opened).
            throw ProductivityError.offline
        }
    }

    static func productivityError(_ error: GatewayProductivityError) -> ProductivityError {
        switch error {
        case .notAvailable: return .unavailable
        case .disconnected: return .offline
        case .changed: return .changed
        case .expired: return .expired
        case .unknownTool, .unknownServer, .unknownProposal: return .notFound
        case .staleRevision: return .staleVersion
        case .rpc(_, _, let reason) where GatewayHarnessText.plain(reason: reason) != nil:
            return .refused(GatewayHarnessText.plain(reason: reason) ?? error.message)
        default: return .refused(error.message)
        }
    }

    /// The answer for one approved proposal. Only `executed` is a success; `executing` means the call is still running.
    static func outcome(of result: GatewayProposalResult) throws -> ProdProposal.State {
        // Decided before this tap (another device, or an earlier send): this tap sent nothing.
        if result.reason == "already_decided" { throw ProductivityError.alreadyDecided }
        switch result.state {
        case .executed: return .executed
        case .executing: return .executing
        case .failed: return .failed
        case .unknown: return .unknown
        case .discarded: return .discarded
        case .expired: return .expired
        case .pending where result.reason == "in_progress": return .executing
        default: throw reasonError(result.reason)
        }
    }

    /// The text for a refusal the gateway explained by its reason. Nothing unknown is shown as success.
    static func reasonError(_ reason: String?) -> ProductivityError {
        switch reason {
        case "changed": return .changed
        case "expired": return .expired
        case "unknown_proposal": return .notFound
        case "server_offline": return .offline
        case "rehearsal": return .refused("A rehearsal cannot be approved. Nothing ran.")
        case "rule_off": return .refused("The tool is now off. Nothing ran.")
        case "already_decided": return .alreadyDecided
        case "store_error": return .refused("The gateway could not save the decision. Nothing ran.")
        default: return .refused("The gateway did not run this. Reload and check it.")
        }
    }

    /// Builds the new arguments for an edit. A value the person did not change keeps its exact type and text. Nested
    /// values, quoted keys, new keys and non-text values cannot be edited here, so they refuse the whole edit.
    static func editedArguments(original: [String: ACP.Value], edited: [ProdProposal.Argument]) throws -> [String: ACP.Value] {
        let refused = ProductivityError.refused("This proposal has values that cannot be edited here. Nothing was saved.")
        guard edited.count == original.count else { throw refused }
        var out = original
        for argument in edited {
            guard let raw = original[argument.key] else { throw refused }
            let shown = ProductivityToolApproval.arguments(from: .object([argument.key: raw]))
            guard shown.count == 1, shown[0].key == argument.key else { throw refused }
            if shown[0].value == argument.value { continue }
            guard raw.stringValue != nil else { throw refused }
            out[argument.key] = .string(argument.value)
        }
        return out
    }

    static func gatewayRule(_ rule: ProdRule) -> GatewayToolRule {
        switch rule {
        case .runs: return .runs
        case .asks: return .asks
        case .off: return .off
        }
    }

    static func prodRule(_ rule: GatewayToolRule) -> ProdRule {
        switch rule {
        case .runs: return .runs
        case .asks: return .asks
        case .off: return .off
        }
    }

    /// A tool not reviewed as it is now is Off at the gateway, whatever rule is stored, so it is shown as Off.
    static func prodTool(_ tool: GatewayRuleTool, revision: Int = 0) -> ProdTool {
        ProdTool(
            name: tool.name,
            title: tool.title.isEmpty ? tool.name : tool.title,
            toolClass: ProdToolClass(rawValue: tool.toolClass.rawValue) ?? .send,
            rule: tool.isNew || tool.isChanged ? .off : prodRule(tool.rule),
            isNew: tool.isNew,
            isChanged: tool.isChanged,
            definition: tool.description,
            schema: tool.inputSchema,
            schemaHash: tool.schemaHash,
            revision: revision,
            reversible: tool.reversible,
            reportsReversible: tool.reportsReversible
        )
    }

    static func prodState(_ state: GatewayProposalState) -> ProdProposal.State {
        switch state {
        case .pending: return .pending
        case .executing: return .executing
        case .executed: return .executed
        case .failed: return .failed
        case .unknown: return .unknown
        case .discarded: return .discarded
        case .expired: return .expired
        case .unrecognised: return .unknown
        }
    }

    /// One proposal as the review screen shows it. The approve label names the real tool. Every argument is listed,
    /// nested ones included, and `blockReason` is set when anything cannot be shown in full.
    static func prodProposal(_ row: GatewayProposal) -> ProdProposal {
        let tool = ProposalReviewModel.visible(row.tool)
        var toolCall: [String: ACP.Value] = [
            "title": .string(row.tool),
            "_meta": .object(["acpcode/tool": .object([
                "server": .string(row.serverId),
                "tool": .string(row.tool),
                "repeat": .int(0),
            ])]),
        ]
        if let args = row.args { toolCall["rawInput"] = args }

        let block: String?
        if row.rehearsal {
            block = rehearsalText
        } else if row.args == nil {
            block = argumentsMissingText
        } else {
            block = ProductivityToolApproval.from(toolCall: .object(toolCall))?.blockReason
        }

        let source: ProdProposal.Source? = row.source?.objectValue.map { object in
            ProdProposal.Source(
                from: object["from"]?.stringValue ?? "",
                time: object["time"]?.stringValue ?? "",
                quote: object["quote"]?.stringValue ?? ""
            )
        }

        return ProdProposal(
            id: row.id,
            kind: "tool",
            title: tool,
            summary: noteText(row.summary),
            toolName: row.tool,
            verb: .runTool,
            arguments: ProductivityToolApproval.arguments(from: row.args),
            argsHash: row.argsHash,
            revision: row.revision,
            whatRuns: "Runs once, with exactly these arguments. It does not run again.",
            expires: date(row.expires) ?? .distantPast,
            source: source,
            state: prodState(row.state),
            approveLabel: "Run \(tool)",
            blockReason: block
        )
    }

    /// True when the arguments hold a number and what this phone decoded does not hash to the gateway's
    /// `argsHash`: a number was rounded or rewritten on the way, so the screen does not show what would run.
    static func inexactNumbers(_ row: GatewayProposal) -> Bool {
        guard let args = row.args, ProposalArgsHash.containsNumber(args) else { return false }
        return ProposalArgsHash.hash(args) != row.argsHash
    }

    /// RFC 3339 with or without fractional seconds. A value that does not parse is nil, and the caller fails closed.
    nonisolated static func date(_ text: String) -> Date? {
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let parsed = fractional.date(from: text) { return parsed }
        let plain = ISO8601DateFormatter()
        plain.formatOptions = [.withInternetDateTime]
        return plain.date(from: text)
    }
}
