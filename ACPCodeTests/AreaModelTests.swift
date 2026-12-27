import XCTest
import ACPClient
@testable import ACPCode

/// The productivity area's counts and the code/workspace split (PLAN 11.3, 11.4, D-152). `AreaRulesTests` covers the
/// approval split, the no-workspace case and reset; these cases cover the counts, the code project list and Recent.
private enum AreaStubError: Error { case unavailable, unused }

private final class AreaStubService: ProductivityService {
    var proposals: [ProdProposal] = []
    var proposalsFail = false
    var routines: [ProdRoutine] = []
    var routinesFail = false

    func pendingProposals() async throws -> [ProdProposal] {
        if proposalsFail { throw AreaStubError.unavailable }
        return proposals
    }
    func routines() async throws -> [ProdRoutine] {
        if routinesFail { throw AreaStubError.unavailable }
        return routines
    }

    func today() async throws -> ProdToday { throw AreaStubError.unused }
    func upcoming() async throws -> [ProdDay] { throw AreaStubError.unused }
    func tasks() async throws -> [ProdTask] { throw AreaStubError.unused }
    func proposal(id: String) async throws -> ProdProposal { throw AreaStubError.unused }
    func approve(id: String, argsHash: String) async throws -> ProdProposal.State { throw AreaStubError.unused }
    func discard(id: String) async throws { throw AreaStubError.unused }
    func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal {
        throw AreaStubError.unused
    }
    func addTask(title: String, clientId: UUID) async throws -> ProdTask { throw AreaStubError.unused }
    func completeTask(id: String) async throws { throw AreaStubError.unused }
    func refresh() async {}
    func toolsServers() async throws -> [ToolsServer] { throw AreaStubError.unused }
    func saveRules(serverId: String, tools: [ProdTool]) async throws { throw AreaStubError.unused }
    func setDefault(serverId: String, enabled: Bool) async throws -> Bool { enabled }
    func startSession(serverIds: [String], shell: Bool) async throws -> String { throw AreaStubError.unused }
    func routine(id: String) async throws -> ProdRoutine { throw AreaStubError.unused }
    func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine { throw AreaStubError.unused }
    func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine { throw AreaStubError.unused }
    func deleteRoutine(id: String) async throws { throw AreaStubError.unused }
    func templates() async throws -> [ProdTemplate] { throw AreaStubError.unused }
    func draftRoutine(description: String) async throws -> ProdRoutine { throw AreaStubError.unused }
    func rehearse(routineId: String) async throws -> ProdRehearsal { throw AreaStubError.unused }
    func files(routineId: String) async throws -> ProdRoutineFiles { throw AreaStubError.unused }
    func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles {
        throw AreaStubError.unused
    }
    func draftRoutine(template id: String) async throws -> ProdRoutine { throw AreaStubError.unused }
    func runNow(routineId: String) async throws -> ProdRoutineRunOutcome { throw AreaStubError.unused }
    func draftStart(description: String, serverIds: [String]) async throws -> ProdDraft { throw AreaStubError.unused }
    func draftStatus(draftId: String?) async throws -> ProdDraft { throw AreaStubError.unused }
    func draftCancel(draftId: String) async throws -> ProdDraft { throw AreaStubError.unused }
    var draftScope: String { "area-stub" }
}

@MainActor
final class AreaModelTests: XCTestCase {
    private func routine(_ id: String, _ marks: [ProdRunMark]) -> ProdRoutine {
        ProdRoutine(id: id, name: id, scheduleText: "Daily", days: [1], times: ["07:00"], isEnabled: true,
                    pausedReason: nil, nextRun: nil, lastRuns: marks, problem: nil, signInHelp: nil, serverIds: [])
    }

    func testRefreshCountsFailedRoutinesByTheirLastRunOnly() async {
        let service = AreaStubService()
        service.routines = [
            routine("r1", [.done, .failed]),
            routine("r2", [.failed, .done]),
            routine("r3", []),
        ]
        let model = ProductivityAreaModel()
        await model.refresh(service: service)
        XCTAssertEqual(model.failedRoutines, 1)
        XCTAssertEqual(model.pendingProposals, 0)
    }

    func testAnUnreachableCountIsNilNotZero() async {
        let service = AreaStubService()
        service.proposalsFail = true
        service.routinesFail = true
        let model = ProductivityAreaModel()
        await model.refresh(service: service)
        XCTAssertNil(model.pendingProposals)
        XCTAssertNil(model.failedRoutines)
    }

    func testRefreshWithNoServiceForgetsTheCountsAndReturnsToCode() async {
        let service = AreaStubService()
        service.routines = [routine("r1", [.failed])]
        let model = ProductivityAreaModel()
        await model.refresh(service: service)
        model.area = .productivity
        await model.refresh(service: nil)
        XCTAssertNil(model.pendingProposals)
        XCTAssertNil(model.failedRoutines)
        XCTAssertEqual(model.area, .code)
    }

    func testCodeProjectsLeaveOutTheWorkspace() throws {
        let code = GatewayProject(id: "p-code", name: "App", path: "/work/app")
        let workspace = GatewayProject(id: "p-ws", name: "Workspace", path: "/work/ws", kind: "productivity")
        XCTAssertEqual(AreaRules.codeProjects([code, workspace]).map(\.id), ["p-code"])
        XCTAssertEqual(AreaRules.workspaceIds([code, workspace]), ["p-ws"])
    }

    func testRecentShowsOnlyWorkspaceSessionsNewestFirstAndAtMostEight() {
        let workspace: Set<String> = ["p-ws"]
        var sessions: [GatewaySession] = []
        for day in 1...10 {
            sessions.append(GatewaySession(
                sessionId: "w\(day)", projectId: "p-ws", title: nil, status: .idle,
                lastActivity: String(format: "2026-12-%02dT09:00:00.000Z", day), headSeq: 0, unread: 0))
        }
        sessions.append(GatewaySession(
            sessionId: "code", projectId: "p-code", title: nil, status: .idle,
            lastActivity: "2026-12-30T09:00:00.000Z", headSeq: 0, unread: 0))
        let recent = AreaRules.recentSessions(sessions, workspace: workspace)
        XCTAssertEqual(recent.count, 8)
        XCTAssertEqual(recent.first?.sessionId, "w10")
        XCTAssertFalse(recent.contains { $0.sessionId == "code" })
        XCTAssertEqual(recent.map(\.sessionId), ["w10", "w9", "w8", "w7", "w6", "w5", "w4", "w3"])
    }
}
