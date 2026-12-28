import Foundation

/// Stands in while the selected gateway with a workspace has no live connection, so Today, Upcoming and Tasks
/// can show the phone's copy (docs/design/productivity-area-plan.md 6.4). Every call says the Mac can't be
/// reached: nothing is read, approved or sent.
@MainActor
final class OfflineProductivityService: ProductivityService {
    let draftScope: String

    init(scope: String) {
        draftScope = scope
    }

    private var offline: ProductivityError { .offline }

    func today() async throws -> ProdToday { throw offline }
    func upcoming() async throws -> [ProdDay] { throw offline }
    func tasks() async throws -> [ProdTask] { throw offline }
    func pendingProposals() async throws -> [ProdProposal] { throw offline }
    func proposal(id: String) async throws -> ProdProposal { throw offline }
    func approve(id: String, argsHash: String) async throws -> ProdProposal.State { throw offline }
    func discard(id: String) async throws { throw offline }
    func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal { throw offline }
    func addTask(title: String, clientId: UUID) async throws -> ProdTask { throw offline }
    func completeTask(id: String) async throws { throw offline }
    func toolsServers() async throws -> [ToolsServer] { throw offline }
    func saveRules(serverId: String, tools: [ProdTool]) async throws { throw offline }
    func setDefault(serverId: String, enabled: Bool) async throws -> Bool { throw offline }
    func startSession(serverIds: [String], shell: Bool) async throws -> String { throw offline }
    func routines() async throws -> [ProdRoutine] { throw offline }
    func routine(id: String) async throws -> ProdRoutine { throw offline }
    func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine { throw offline }
    func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine { throw offline }
    func deleteRoutine(id: String) async throws { throw offline }
    func templates() async throws -> [ProdTemplate] { throw offline }
    func draftRoutine(description: String) async throws -> ProdRoutine { throw offline }
    func rehearse(routineId: String) async throws -> ProdRehearsal { throw offline }
    func files(routineId: String) async throws -> ProdRoutineFiles { throw offline }
    func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles {
        throw offline
    }
}
