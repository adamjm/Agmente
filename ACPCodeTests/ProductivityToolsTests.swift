import Foundation
import Testing
import ACPClient
@testable import ACPCode

/// The sample service, with the calls the screens make recorded, and switches to make a save fail or the gateway offline.
/// Shared by the Tools, routine and builder tests.
@MainActor
final class ToolsTestService: ProductivityService {
    let base: SampleProductivityService
    var offline = false
    var saveError: ProductivityError?
    /// Makes every Notes tool Allow in what `toolsServers()` returns, to check that unreviewed tools still show Ask.
    var forceRunsOnNotes = false
    private(set) var savedCalls: [(serverId: String, tools: [ProdTool])] = []
    /// Changes what the gateway would answer, as another device or a changed server definition would.
    var change: ((ProdServer) -> ProdServer)?
    var defaultError: ProductivityError?
    private(set) var defaultCalls: [(serverId: String, enabled: Bool)] = []
    private(set) var startCalls: [(serverIds: [String], shell: Bool)] = []
    /// Runs while `toolsServers()` is on its way, as a person's tap would.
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

    func toolsServers() async throws -> [ToolsServer] {
        if offline { throw ProductivityError.offline }
        beforeServersReturn?()
        var list = try await base.toolsServers()
        if forceRunsOnNotes {
            list = list.map { row in
                guard row.id == "notes" else { return row }
                var copy = row
                copy.server.tools = row.server.tools.map { tool in
                    var runs = tool
                    runs.rule = .runs
                    return runs
                }
                return copy
            }
        }
        if let change {
            list = list.map { ToolsServer(server: change($0.server), entry: $0.entry) }
        }
        return list
    }

    func saveRules(serverId: String, tools: [ProdTool]) async throws {
        savedCalls.append((serverId: serverId, tools: tools))
        if let saveError { throw saveError }
        try await base.saveRules(serverId: serverId, tools: tools)
    }

    func setDefault(serverId: String, enabled: Bool) async throws -> Bool {
        defaultCalls.append((serverId: serverId, enabled: enabled))
        if let defaultError { throw defaultError }
        return try await base.setDefault(serverId: serverId, enabled: enabled)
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

/// New sandboxed session (plan 6.8): which servers start on, and the shell switch.
@MainActor
struct NewAssistantSessionTests {
    /// A new session gets the servers on for new sessions on the Tools screen, and the sheet cannot change them.
    @Test func sessionStartsWithTheServersOnForNewSessions() async {
        let model = NewAssistantSessionModel(service: ToolsTestService())
        await model.load()
        #expect(model.sessionServerIds == ["mail", "calendar"])
        #expect(model.getsServer("notes") == false)
        #expect(model.getsServer("tasks") == false)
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

    /// A gateway with no shell runner says why the switch is off, instead of failing at Start.
    @Test func theShellSwitchIsOffAndExplainedWhenTheGatewayHasNoShellRunner() {
        let model = NewAssistantSessionModel(service: ToolsTestService())
        model.setRunnerChoices([GatewayRunner(id: "omp", name: "Assistant", productivity: true)])
        model.setWorkspaceRunners(standard: "omp", shell: "")
        #expect(model.shellAllowed == false)
        #expect(model.shellNote == "Shell commands are not set up on this gateway.")
        model.requestShell(true)
        #expect(model.shellConfirmationPending == false)
    }

    @Test func theShellNoteNamesTheAgentThatHasShellCommands() {
        let model = NewAssistantSessionModel(service: ToolsTestService())
        model.setRunnerChoices([
            GatewayRunner(id: "omp", name: "Assistant", productivity: true),
            GatewayRunner(id: "claude", name: "Claude Code", productivity: true),
        ])
        model.setWorkspaceRunners(standard: "omp", shell: "omp-shell")
        #expect(model.shellNote == NewSessionCopy.shellOffEachTimeFooter)
        model.chooseRunner("claude")
        #expect(model.shellNote == "Only Assistant can run shell commands here.")
    }

    @Test func theOptionsRowSaysWhatDiffersFromTheDefault() async {
        let model = NewAssistantSessionModel(service: ToolsTestService())
        await model.load()
        #expect(model.optionsLine == "Default")
        model.requestShell(true)
        model.confirmShell()
        #expect(model.optionsLine == "Shell commands on")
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

    @Test func oneScreenStartsOneSession() async {
        let service = ToolsTestService()
        let model = NewAssistantSessionModel(service: service)
        #expect(model.canStart == false)
        await model.load()
        await model.start(onStart: { _ in })
        await model.start(onStart: { _ in })
        #expect(service.startCalls.count == 1)
    }

    @Test func theSubtitleUsesTheWordsOfTheToolsScreen() async {
        let model = NewAssistantSessionModel(service: ToolsTestService())
        await model.load()
        let mail = model.servers.first { $0.id == "mail" }
        #expect(mail.map(model.subtitle) == "3 allowed, 2 ask")
        #expect(!NewAssistantSessionModel.sandboxNote.contains("rule"))
    }
}
