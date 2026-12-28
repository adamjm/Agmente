import Foundation
import Testing
@testable import ACPCode

/// Routines screen (plan 6.13): the model against the sample service, and the run marks.
@MainActor
struct ProductivityRoutinesTests {
    /// Records each confirmation the gate was asked for.
    final class RecordingGate: ProductivityGate, @unchecked Sendable {
        var result: Bool
        private(set) var asks: [String] = []
        init(result: Bool) { self.result = result }
        func confirm(reason: String) async -> Bool {
            asks.append(reason)
            return result
        }
    }

    /// The sample service, but any call can be made to fail as the Mac would fail it.
    @MainActor
    final class FlakyService: ProductivityService {
        let base: SampleProductivityService
        var routinesError: ProductivityError?
        var setError: ProductivityError?
        /// Runs after `routines()` has taken its snapshot and before it returns it.
        var beforeRoutinesReturn: (() async -> Void)?

        init(base: SampleProductivityService) { self.base = base }

        func today() async throws -> ProdToday { try await base.today() }
        func upcoming() async throws -> [ProdDay] { try await base.upcoming() }
        func tasks() async throws -> [ProdTask] { try await base.tasks() }
        func pendingProposals() async throws -> [ProdProposal] { try await base.pendingProposals() }
        func proposal(id: String) async throws -> ProdProposal { try await base.proposal(id: id) }
        func approve(id: String, argsHash: String) async throws -> ProdProposal.State {
            try await base.approve(id: id, argsHash: argsHash)
        }
        func discard(id: String) async throws { try await base.discard(id: id) }
        func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal {
            try await base.edit(id: id, argsHash: argsHash, arguments: arguments)
        }
        func addTask(title: String, clientId: UUID) async throws -> ProdTask {
            try await base.addTask(title: title, clientId: clientId)
        }
        func completeTask(id: String) async throws { try await base.completeTask(id: id) }
        func toolsServers() async throws -> [ToolsServer] { try await base.toolsServers() }
        func saveRules(serverId: String, tools: [ProdTool]) async throws {
            try await base.saveRules(serverId: serverId, tools: tools)
        }
        func setDefault(serverId: String, enabled: Bool) async throws -> Bool { enabled }
        func startSession(serverIds: [String], shell: Bool) async throws -> String {
            try await base.startSession(serverIds: serverIds, shell: shell)
        }
        func routines() async throws -> [ProdRoutine] {
            if let routinesError { throw routinesError }
            let list = try await base.routines()
            if let hook = beforeRoutinesReturn {
                beforeRoutinesReturn = nil
                await hook()
            }
            return list
        }
        func routine(id: String) async throws -> ProdRoutine { try await base.routine(id: id) }
        func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine { try await base.saveRoutine(routine) }
        func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine {
            if let setError { throw setError }
            return try await base.setRoutineEnabled(id: id, enabled: enabled)
        }
        func deleteRoutine(id: String) async throws { try await base.deleteRoutine(id: id) }
        func templates() async throws -> [ProdTemplate] { try await base.templates() }
        func draftRoutine(description: String) async throws -> ProdRoutine {
            try await base.draftRoutine(description: description)
        }
        func rehearse(routineId: String) async throws -> ProdRehearsal { try await base.rehearse(routineId: routineId) }
        func files(routineId: String) async throws -> ProdRoutineFiles { try await base.files(routineId: routineId) }
        func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles {
            try await base.saveFiles(routineId: routineId, currentVersion: currentVersion, agent: agent, skill: skill)
        }
    }

    private func makeModel(gate: RecordingGate = RecordingGate(result: true)) -> (RoutinesModel, SampleProductivityService, RecordingGate) {
        let service = SampleProductivityService(now: Date())
        return (RoutinesModel(service: service, gate: gate), service, gate)
    }

    @Test func loadShowsTheRoutinesInServiceOrder() async {
        let (model, _, _) = makeModel()
        #expect(model.state == .loading)
        await model.load()
        #expect(model.state == .loaded)
        #expect(model.routines.map(\.name) == ["Morning review", "Follow-up chaser", "Week ahead"])
        #expect(model.isOffline == false)
    }

    @Test func nextRunIsTheEarliestRunOfASwitchedOnRoutine() async {
        let (model, _, _) = makeModel()
        await model.load()
        // Week ahead is off, so it is left out. Follow-up chaser runs at 12:00 today, before Morning review tomorrow.
        let earliest = model.routines.filter(\.isEnabled).compactMap(\.nextRun).min()
        #expect(earliest != nil)
        #expect(model.nextRunText == "Next: Follow-up chaser at \(ProdFormat.time(earliest!, in: .current))")
    }

    @Test func aRoutineWithAnOpenRunIsRunning() {
        var routine = ProdRoutine(id: "x", name: "Test", scheduleText: "Daily", days: [1], times: ["07:00"],
                                  isEnabled: true, nextRun: nil, lastRuns: [.done, .running],
                                  problem: nil, signInHelp: nil, serverIds: [])
        #expect(RoutinesModel.isRunning(routine))
        routine.lastRuns = [.done, .failed]
        #expect(RoutinesModel.isRunning(routine) == false)
    }

    @Test func turningOffNeedsNoGate() async {
        let (model, _, gate) = makeModel()
        await model.load()
        await model.setEnabled(id: "r1", enabled: false)
        #expect(gate.asks.isEmpty)
        let routine = model.routines.first { $0.id == "r1" }
        #expect(routine?.isEnabled == false)
        #expect(routine?.pausedReason == "Paused by you")
    }

    @Test func turningOnAsksTheGateAndUpdatesTheRoutine() async {
        let (model, _, gate) = makeModel()
        await model.load()
        await model.setEnabled(id: "r1", enabled: false)
        await model.setEnabled(id: "r1", enabled: true)
        #expect(gate.asks == ["Turn on Morning review"])
        #expect(model.routines.first { $0.id == "r1" }?.isEnabled == true)
    }

    @Test func aRefusedGateChangesNothing() async {
        let (model, _, gate) = makeModel(gate: RecordingGate(result: false))
        await model.load()
        // Week ahead is off and not rehearsed, so only the gate stands between it and the service.
        await model.setEnabled(id: "r3", enabled: true)
        #expect(gate.asks.count == 1)
        #expect(model.routines.first { $0.id == "r3" }?.isEnabled == false)
        #expect(model.notice == nil)
    }

    @Test func turningOnAnUnrehearsedRoutineShowsTheReason() async {
        let (model, _, _) = makeModel()
        await model.load()
        await model.setEnabled(id: "r3", enabled: true)
        #expect(model.routines.first { $0.id == "r3" }?.isEnabled == false)
        #expect(model.notice == ProductivityError.notRehearsed.message)
    }

    @Test func anOfflineReadKeepsTheSavedRoutinesAndTurnsSwitchesOff() async {
        let service = FlakyService(base: SampleProductivityService(now: Date()))
        let model = RoutinesModel(service: service, gate: RecordingGate(result: true))
        await model.load()
        service.routinesError = .offline
        await model.load()
        #expect(model.isOffline)
        #expect(model.state == .loaded)
        #expect(model.routines.count == 3)
        #expect(model.routines.allSatisfy { !model.canToggle($0) })
    }

    @Test func anOfflineReadWithNoSavedCopyFails() async {
        let service = FlakyService(base: SampleProductivityService(now: Date()))
        service.routinesError = .offline
        let model = RoutinesModel(service: service, gate: RecordingGate(result: true))
        await model.load()
        #expect(model.state == .failed(ProductivityError.offline.message))
        #expect(model.routines.isEmpty)
    }

    @Test func aFailedChangeKeepsTheRowAndShowsTheReason() async {
        let service = FlakyService(base: SampleProductivityService(now: Date()))
        let model = RoutinesModel(service: service, gate: RecordingGate(result: true))
        await model.load()
        service.setError = .offline
        await model.setEnabled(id: "r1", enabled: false)
        #expect(model.notice == ProductivityError.offline.message)
        #expect(model.routines.first { $0.id == "r1" }?.isEnabled == true)
    }

    @Test func deleteWaitsForConfirmation() async {
        let (model, _, _) = makeModel()
        await model.load()
        model.requestDelete(model.routines[1])
        #expect(model.deleteCandidate?.id == "r2")
        #expect(model.routines.count == 3)

        model.cancelDelete()
        #expect(model.deleteCandidate == nil)
        #expect(model.routines.count == 3)

        model.requestDelete(model.routines[1])
        await model.confirmDelete()
        #expect(model.routines.map(\.id) == ["r1", "r3"])
        #expect(model.deleteCandidate == nil)
    }

    @Test func deleteStillHappensWhenTheDialogClosesFirst() async {
        let (model, service, _) = makeModel()
        await model.load()
        let shown = model.routines[1]
        model.requestDelete(shown)
        // SwiftUI clears the dialog's binding before the button's task runs.
        model.cancelDelete()
        await model.confirmDelete(shown)
        #expect(service.routineList.map(\.id) == ["r1", "r3"])
    }

    @Test func anOlderReadDoesNotBringBackADeletedRoutine() async {
        let service = FlakyService(base: SampleProductivityService(now: Date()))
        let model = RoutinesModel(service: service, gate: RecordingGate(result: true))
        await model.load()
        service.beforeRoutinesReturn = {
            model.requestDelete(model.routines[1])
            await model.confirmDelete()
        }
        await model.load()
        #expect(model.routines.map(\.id) == ["r1", "r3"])
    }

    @Test func nothingCanBeDeletedWhileOffline() async {
        let service = FlakyService(base: SampleProductivityService(now: Date()))
        let model = RoutinesModel(service: service, gate: RecordingGate(result: true))
        await model.load()
        service.routinesError = .offline
        await model.load()
        model.requestDelete(model.routines[1])
        #expect(model.deleteCandidate == nil)
        await model.confirmDelete(model.routines[1])
        #expect(service.base.routineList.count == 3)
    }

    @Test func aSwitchedOffRoutineIsNotNext() async {
        let (model, _, _) = makeModel()
        await model.load()
        await model.setEnabled(id: "r2", enabled: false)
        #expect(model.nextRunText?.hasPrefix("Next: Morning review") == true)
    }

    @Test func deletingEveryRoutineShowsTheEmptyState() async {
        let (model, _, _) = makeModel()
        await model.load()
        for routine in model.routines {
            model.requestDelete(routine)
            await model.confirmDelete()
        }
        #expect(model.routines.isEmpty)
        #expect(model.state == .empty)
    }

    @Test func signInHelpIsShownOnlyWhenAskedFor() async {
        let (model, _, _) = makeModel()
        await model.load()
        let routine = model.routines[1]
        #expect(model.isHelpShown(routine) == false)
        model.toggleHelp(routine)
        #expect(model.isHelpShown(routine))
        model.toggleHelp(routine)
        #expect(model.isHelpShown(routine) == false)
    }
}

struct ProductivityRunMarksTests {
    @Test func summaryReadsAsTheWireframeDoes() {
        let marks: [ProdRunMark] = [.done, .done, .done, .missed, .done, .done, .needsApproval]
        #expect(RunMarks.summary(marks) == "Last 7 runs: 5 done, 1 missed, 1 needs approval")
    }

    @Test func onlyTheLastSevenRunsCount() {
        let marks: [ProdRunMark] = [.failed, .failed, .done, .done, .done, .done, .done, .done, .done]
        #expect(RunMarks.recent(marks).count == RunMarks.window)
        #expect(RunMarks.summary(marks) == "Last 7 runs: 7 done")
    }

    @Test func aSingleRunAndNoRuns() {
        #expect(RunMarks.summary([.failed]) == "Last run: 1 failed")
        #expect(RunMarks.summary([]) == "No runs yet")
    }

    @Test func everyMarkHasAGlyphAndAWordOfItsOwn() {
        let all: [ProdRunMark] = [.done, .needsApproval, .failed, .missed, .running]
        #expect(all.map(RunMarks.word) == ["Done", "Needs approval", "Failed", "Missed", "Running"])
        #expect(Set(all.map(RunMarks.glyph)).count == all.count)
        #expect(all.allSatisfy { !RunMarks.glyph($0).isEmpty })
    }

    @Test func legendListsTheFourFinishedMarks() {
        #expect(RunMarks.legend == [.done, .needsApproval, .failed, .missed])
    }
}
