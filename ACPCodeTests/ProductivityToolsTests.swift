import Foundation
import Testing
import ACPClient
@testable import ACPCode

/// The sample service, with the calls the screens make recorded, and switches to make a save fail or the gateway offline.
@MainActor
final class ToolsTestService: ProductivityService {
    let base: SampleProductivityService
    var offline = false
    var saveError: ProductivityError?
    /// Makes every Notes tool Runs in what `servers()` returns, to check that unreviewed tools still show Off.
    var forceRunsOnNotes = false
    /// When set, every tool reports the reversible flag, and the ones named here are reversible.
    var reportingReversible: Set<String>?
    private(set) var savedCalls: [(serverId: String, tools: [ProdTool])] = []
    private(set) var startCalls: [(serverIds: [String], shell: Bool)] = []
    /// Runs while `servers()` is on its way, as a person's tap would.
    var beforeServersReturn: (() -> Void)?
    var routineSwitchError: ProductivityError?

    init(now: Date = Date()) {
        base = SampleProductivityService(now: now)
    }

    func today() async throws -> ProdToday { try await base.today() }
    func upcoming() async throws -> [ProdDay] { try await base.upcoming() }
    func tasks() async throws -> [ProdTask] { try await base.tasks() }
    func pendingProposals() async throws -> [ProdProposal] { try await base.pendingProposals() }
    func proposal(id: String) async throws -> ProdProposal { try await base.proposal(id: id) }
    func approve(id: String, argsHash: String) async throws -> ProdProposal.State { try await base.approve(id: id, argsHash: argsHash) }
    func discard(id: String) async throws { try await base.discard(id: id) }
    func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal {
        try await base.edit(id: id, argsHash: argsHash, arguments: arguments)
    }
    func addTask(title: String, clientId: UUID) async throws -> ProdTask { try await base.addTask(title: title, clientId: clientId) }
    func completeTask(id: String) async throws { try await base.completeTask(id: id) }

    func servers() async throws -> [ProdServer] {
        if offline { throw ProductivityError.offline }
        beforeServersReturn?()
        var list = try await base.servers()
        if forceRunsOnNotes {
            list = list.map { server in
                guard server.id == "notes" else { return server }
                var copy = server
                copy.tools = server.tools.map { tool in
                    var runs = tool
                    runs.rule = .runs
                    return runs
                }
                return copy
            }
        }
        if let reporting = reportingReversible {
            list = list.map { server in
                var copy = server
                copy.tools = server.tools.map { tool in
                    var marked = tool
                    marked.reportsReversible = true
                    marked.reversible = reporting.contains(tool.name)
                    return marked
                }
                return copy
            }
        }
        return list
    }

    func saveRules(serverId: String, tools: [ProdTool]) async throws {
        savedCalls.append((serverId: serverId, tools: tools))
        if let saveError { throw saveError }
        try await base.saveRules(serverId: serverId, tools: tools)
    }

    func startSession(serverIds: [String], shell: Bool) async throws -> String {
        startCalls.append((serverIds: serverIds, shell: shell))
        return try await base.startSession(serverIds: serverIds, shell: shell)
    }

    func routines() async throws -> [ProdRoutine] { try await base.routines() }
    func routine(id: String) async throws -> ProdRoutine { try await base.routine(id: id) }
    func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine { try await base.saveRoutine(routine) }
    func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine {
        if let routineSwitchError { throw routineSwitchError }
        return try await base.setRoutineEnabled(id: id, enabled: enabled)
    }
    func deleteRoutine(id: String) async throws { try await base.deleteRoutine(id: id) }
    func templates() async throws -> [ProdTemplate] { try await base.templates() }
    func draftRoutine(description: String) async throws -> ProdRoutine { try await base.draftRoutine(description: description) }
    func rehearse(routineId: String) async throws -> ProdRehearsal { try await base.rehearse(routineId: routineId) }
    func files(routineId: String) async throws -> ProdRoutineFiles { try await base.files(routineId: routineId) }
    func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles {
        try await base.saveFiles(routineId: routineId, currentVersion: currentVersion, agent: agent, skill: skill)
    }
}

/// Tests for the Tools, Tool rules and New sandboxed session models (plan 6.6 to 6.8).
@MainActor
struct ProductivityToolsTests {

    // MARK: - Tools (6.6)

    @Test func summaryCountsRunsAsksAndOff() async {
        let model = ToolsModel(service: ToolsTestService())
        await model.load()
        let mail = model.servers.first { $0.id == "mail" }!
        #expect(model.summary(for: mail) == "3 run by themselves, 2 ask, 3 off")
        let calendar = model.servers.first { $0.id == "calendar" }!
        #expect(model.summary(for: calendar) == "1 runs by itself, 2 ask")
    }

    @Test func needsAttentionHoldsOfflineAndReviewServers() async {
        let model = ToolsModel(service: ToolsTestService())
        await model.load()
        #expect(model.ready.map(\.id) == ["mail", "calendar"])
        #expect(model.needsAttention.map(\.id) == ["tasks", "notes"])
    }

    @Test func reviewAndOfflineRowsSayWhy() async {
        let model = ToolsModel(service: ToolsTestService())
        await model.load()
        let notes = model.servers.first { $0.id == "notes" }!
        let tasks = model.servers.first { $0.id == "tasks" }!
        #expect(model.attentionText(for: notes) == "2 new or changed tools are off")
        #expect(model.badge(for: notes)?.text == "Review")
        #expect(model.attentionText(for: tasks)?.hasPrefix("Can't be reached since") == true)
        #expect(model.badge(for: tasks)?.text == "Offline")
    }

    @Test func usedByNamesEachRoutineOnce() async {
        let model = ToolsModel(service: ToolsTestService())
        await model.load()
        #expect(model.routineTitle == "3 routines")
        #expect(model.routineDetail == "Morning review and 2 more")
    }

    @Test func gatewayOfflineKeepsTheLastListAndSaysSo() async {
        let service = ToolsTestService()
        let model = ToolsModel(service: service)
        await model.load()
        service.offline = true
        await model.load()
        #expect(model.isOffline)
        #expect(model.servers.count == 4)
        #expect(model.errorMessage == ProductivityError.offline.message)
    }

    // MARK: - Tool rules (6.7)

    @Test func sendToolCannotBeRuns() async {
        let model = ToolRulesModel(service: ToolsTestService(), serverId: "mail", gate: OpenProductivityGate())
        await model.load()
        #expect(model.allowedRules("send_message") == [.asks, .off])
        #expect(model.disabledReason("send_message", .runs) == "Always asks")
        #expect(model.setRule(.runs, for: "send_message") == false)
        #expect(model.rule("send_message") == .asks)
    }

    @Test func deleteToolCannotBeRunsEvenWhenMovedToReads() async {
        let model = ToolRulesModel(service: ToolsTestService(), serverId: "mail", gate: OpenProductivityGate())
        await model.load()
        #expect(model.setRule(.runs, for: "delete_message") == false)
        #expect(model.moveTool("delete_message") == false)
        #expect(model.toolClass("delete_message") == .send)
        #expect(model.rule("delete_message") == .off)
    }

    @Test func changeToolCanBeRunsAndMovedToReads() async {
        let model = ToolRulesModel(service: ToolsTestService(), serverId: "mail", gate: OpenProductivityGate())
        await model.load()
        #expect(model.setRule(.runs, for: "create_draft"))
        #expect(model.moveTool("create_draft"))
        #expect(model.readRows.map(\.name).contains("create_draft"))
        #expect(model.rule("create_draft") == .runs)
    }

    @Test func newToolsAreOffUntilSavedEvenIfTheGatewaySentRuns() async {
        let service = ToolsTestService()
        service.forceRunsOnNotes = true
        let model = ToolRulesModel(service: service, serverId: "notes", gate: OpenProductivityGate())
        await model.load()
        #expect(model.reviewRows.map(\.name) == ["search_notes", "create_note"])
        #expect(model.reviewRows.allSatisfy { $0.review == "New" })
        #expect(model.rule("search_notes") == .off)
        #expect(model.hasUnsavedChanges == false)
    }

    @Test func noSaveHappensWithoutTheGate() async {
        let service = ToolsTestService()
        let model = ToolRulesModel(service: service, serverId: "mail", gate: OpenProductivityGate(result: false))
        await model.load()
        model.setRule(.asks, for: "move_message")
        let saved = await model.save()
        #expect(saved == false)
        #expect(service.savedCalls.isEmpty)
        #expect(model.hasUnsavedChanges)
    }

    @Test func saveWithTheGateSendsTheRulesAndReloads() async {
        let service = ToolsTestService()
        let model = ToolRulesModel(service: service, serverId: "mail", gate: OpenProductivityGate(result: true))
        await model.load()
        model.setRule(.asks, for: "move_message")
        let saved = await model.save()
        #expect(saved)
        #expect(service.savedCalls.count == 1)
        #expect(service.savedCalls.first?.tools.first { $0.name == "move_message" }?.rule == .asks)
        #expect(model.hasUnsavedChanges == false)
        #expect(model.rule("move_message") == .asks)
    }

    @Test func staleRevisionAsksForAReload() async {
        let service = ToolsTestService()
        service.saveError = .staleVersion
        let model = ToolRulesModel(service: service, serverId: "mail", gate: OpenProductivityGate(result: true))
        await model.load()
        model.setRule(.asks, for: "move_message")
        let saved = await model.save()
        #expect(saved == false)
        #expect(model.errorMessage == "Changed elsewhere. Reload.")
        #expect(model.hasUnsavedChanges)
    }

    @Test func movingASendingToolIsRefused() async {
        let model = ToolRulesModel(service: ToolsTestService(), serverId: "mail", gate: OpenProductivityGate())
        await model.load()
        #expect(model.moveTool("send_message") == false)
        #expect(model.toolClass("send_message") == .send)
    }

    // MARK: - New sandboxed session (6.8)

    @Test func sessionStartsWithReachableServersThatAreReviewed() async {
        let model = NewAssistantSessionModel(service: ToolsTestService())
        await model.load()
        #expect(model.enabledIds == ["mail", "calendar"])
        #expect(model.isOn("notes") == false)
        #expect(model.isOn("tasks") == false)
    }

    @Test func unreachableServerCannotBeSwitchedOn() async {
        let model = NewAssistantSessionModel(service: ToolsTestService())
        await model.load()
        model.setEnabled("tasks", true)
        #expect(model.isOn("tasks") == false)
    }

    @Test func startPassesTheEnabledServersAndShellOff() async {
        let service = ToolsTestService()
        let model = NewAssistantSessionModel(service: service)
        await model.load()
        var started: String?
        await model.start(onStart: { started = $0 })
        #expect(started == "sample-session")
        #expect(service.startCalls.count == 1)
        #expect(service.startCalls.first?.serverIds == ["mail", "calendar"])
        #expect(service.startCalls.first?.shell == false)
    }

    @Test func shellNeedsConfirmationBeforeItIsOn() async {
        let service = ToolsTestService()
        let model = NewAssistantSessionModel(service: service)
        await model.load()
        model.requestShell(true)
        #expect(model.shellConfirmationPending)
        #expect(model.shellOn == false)
        model.cancelShell()
        #expect(model.shellOn == false)

        model.requestShell(true)
        model.confirmShell()
        #expect(model.shellOn)
        await model.start(onStart: { _ in })
        #expect(service.startCalls.last?.shell == true)
    }

    /// Shell commands come only from the switch the person confirmed, never from the agent menu (D-138).
    @Test func theAgentMenuNeverOffersTheRunnerWithShell() {
        let model = NewAssistantSessionModel(service: ToolsTestService())
        model.setRunnerChoices([
            GatewayRunner(id: "omp-shell", name: "omp with shell", productivity: true),
            GatewayRunner(id: "omp", name: "omp", productivity: true),
            GatewayRunner(id: "claude", name: "Claude Code", productivity: true),
        ])
        model.setWorkspaceRunners(standard: "omp", shell: "omp-shell")
        #expect(model.runnerChoices.map(\.id) == ["omp", "claude"])
        #expect(model.runnerId == "omp")

        model.requestShell(true)
        model.confirmShell()
        #expect(model.shellOn)
        model.chooseRunner("claude")
        #expect(model.shellOn == false)
        model.requestShell(true)
        #expect(model.shellConfirmationPending == false)
    }

    @Test func offlineGatewayBlocksStart() async {
        let service = ToolsTestService()
        service.offline = true
        let model = NewAssistantSessionModel(service: service)
        await model.load()
        #expect(model.isOffline)
        #expect(model.canStart == false)
        await model.start(onStart: { _ in })
        #expect(service.startCalls.isEmpty)
    }

    // MARK: - Review fixes

    @Test func newToolsCanBeSavedAsOffWithoutAnotherChange() async {
        let service = ToolsTestService()
        let model = ToolRulesModel(service: service, serverId: "notes", gate: OpenProductivityGate())
        await model.load()
        #expect(model.canSave)
        #expect(await model.save())
        #expect(service.savedCalls.first?.tools.allSatisfy { $0.rule == .off } == true)
        #expect(model.reviewRows.isEmpty)
        #expect(model.canSave == false)
    }

    @Test func searchNeverHidesToolsWaitingForReview() async {
        let model = ToolRulesModel(service: ToolsTestService(), serverId: "notes", gate: OpenProductivityGate())
        await model.load()
        model.searchText = "no such tool"
        #expect(model.reviewRows.count == 2)
    }

    @Test func reloadKeepsTheSwitchesThePersonSet() async {
        let model = NewAssistantSessionModel(service: ToolsTestService())
        await model.load()
        model.setEnabled("mail", false)
        model.setEnabled("notes", true)
        await model.load()
        #expect(model.enabledIds == ["calendar", "notes"])
    }

    @Test func oneScreenStartsOneSession() async {
        let service = ToolsTestService()
        let model = NewAssistantSessionModel(service: service)
        #expect(model.canStart == false)
        await model.load()
        await model.start(onStart: { _ in })
        await model.start(onStart: { _ in })
        #expect(service.startCalls.count == 1)
    }
}
