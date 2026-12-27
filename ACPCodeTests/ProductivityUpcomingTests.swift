import Foundation
import Testing
@testable import ACPCode

// Upcoming screen logic (ProductivityUpcomingTests for docs/design/productivity-area-plan.md section 6.2).
// The model is tested against the sample service; the view is not tested.

@MainActor
struct ProductivityUpcomingTests {
    private let calendar = Calendar.current

    private func loadedModel() async -> UpcomingModel {
        ProdFormat.adopt(.current) // another test may have left a gateway zone, where "tomorrow" is another day
        let model = UpcomingModel(service: SampleProductivityService(now: Date()))
        await model.load()
        return model
    }

    private func day(_ offset: Int, events: [ProdEvent] = [], due: [ProdTask] = [], routines: [String] = []) -> ProdDay {
        let start = calendar.startOfDay(for: Date())
        let date = calendar.date(byAdding: .day, value: offset, to: start)!
        return ProdDay(date: date, events: events, due: due, routines: routines)
    }

    private func event(_ id: String, start: TimeInterval, allDay: Bool = false) -> ProdEvent {
        let base = Date(timeIntervalSince1970: 1_800_000_000)
        return ProdEvent(id: id, title: id, start: base.addingTimeInterval(start),
                         end: base.addingTimeInterval(start + 1800), detail: "", isAllDay: allDay)
    }

    @Test func loadsFourteenDaysAndListsOnlyDaysWithRows() async {
        let model = await loadedModel()
        #expect(model.phase == .loaded)
        #expect(model.stripDays.count == 14)
        #expect(model.stripDays.first.map { calendar.isDateInTomorrow($0.date) } == true)
        // Sample data has rows on tomorrow, the third day and the fourth day only.
        #expect(model.listDays.count == 3)
        #expect(!model.listDays.contains { $0.date == model.stripDays[1].date })
    }

    @Test func stripCountsEventsAndOpenDueTasksButNotRoutines() async {
        let model = await loadedModel()
        // Tomorrow: two events (one tentative) and a routine, which is not counted.
        #expect(model.stripCount(model.stripDays[0]) == 2)
        // The second day is empty, so no number.
        #expect(model.stripCount(model.stripDays[1]) == nil)
        // The third day has one due task.
        #expect(model.stripCount(model.stripDays[2]) == 1)
    }

    @Test func rowsFollowAllDayThenTimedThenDueThenRoutines() {
        let due = ProdTask(id: "t1", title: "Due thing")
        let rows = UpcomingLogic.rows(for: day(1,
            events: [event("late", start: 7200), event("early", start: 3600), event("allday", start: 0, allDay: true)],
            due: [due], routines: ["Morning review"]))
        #expect(rows.map(\.id) == ["event-allday", "event-early", "event-late", "due-t1", "routine-Morning review"])
    }

    @Test func tentativeRowLinksToItsProposalAndFlagsPassThrough() async {
        let model = await loadedModel()
        let rows = model.rows(for: model.listDays[0])
        guard case .event(let early) = rows[0], case .event(let call) = rows[1] else {
            Issue.record("Expected two event rows first on tomorrow")
            return
        }
        #expect(early.flags == [.early])
        #expect(call.isTentative)
        #expect(model.proposalId(for: call) == "p1")
        #expect(model.proposalId(for: early) == nil)
    }

    @Test func headersNameTomorrowAndCountRowsByKind() async {
        let model = await loadedModel()
        #expect(model.dayTitle(model.listDays[0]).hasPrefix("Tomorrow, "))
        #expect(!model.dayTitle(model.listDays[1]).hasPrefix("Tomorrow"))
        #expect(model.countsText(model.listDays[0]) == "2 events, 1 routine")
        #expect(model.countsText(model.listDays[1]) == "1 due")
    }

    @Test func stripLabelNamesTheDayAndItemCount() async {
        let model = await loadedModel()
        #expect(model.stripLabel(model.stripDays[0]).hasSuffix(", 2 items"))
        #expect(model.stripLabel(model.stripDays[1]).hasSuffix(", no items"))
        #expect(model.stripLabel(model.stripDays[2]).hasSuffix(", 1 item"))
    }

    @Test func aDayShowsTenRowsThenACountUntilExpanded() {
        let rows = (1...12).map { UpcomingRow.routine("R\($0)") }
        let collapsed = UpcomingLogic.visible(rows, expanded: false)
        #expect(collapsed.shown.count == 10)
        #expect(collapsed.hidden == 2)
        let expanded = UpcomingLogic.visible(rows, expanded: true)
        #expect(expanded.shown.count == 12)
        #expect(expanded.hidden == 0)
    }

    @Test func completingADueTaskRemovesItFromTheDay() async {
        let model = await loadedModel()
        let dueDay = model.listDays[1]
        let task = dueDay.due[0]
        await model.complete(task)
        #expect(model.actionError == nil)
        guard let after = model.days.first(where: { $0.date == dueDay.date }) else {
            Issue.record("The day should still be there")
            return
        }
        #expect(!model.rows(for: after).map(\.id).contains("due-\(task.id)"))
        #expect(model.stripCount(after) == nil)
    }

    @Test func visibleRoutinesAreNotCountedInTheStripButAreInTheRows() {
        let routineOnly = day(2, routines: ["Week ahead"])
        #expect(UpcomingLogic.stripCount(routineOnly) == nil)
        #expect(UpcomingLogic.rows(for: routineOnly).map(\.id) == ["routine-Week ahead"])
        #expect(UpcomingLogic.countsText(routineOnly) == "1 routine")
    }

    @Test func aFailedFirstLoadShowsTheErrorAndARetryRecovers() async {
        let service = UpcomingStubService()
        service.failUpcoming = true
        let model = UpcomingModel(service: service)
        await model.load()
        #expect(model.phase == .failed(ProductivityError.offline.message))
        service.failUpcoming = false
        await model.load()
        #expect(model.phase == .loaded)
    }

    @Test func aFailedReloadKeepsTheDaysOnScreen() async {
        let service = UpcomingStubService()
        service.days = [day(1, routines: ["Morning review"])]
        let model = UpcomingModel(service: service)
        await model.load()
        service.failUpcoming = true
        await model.load()
        #expect(model.phase == .loaded)
        #expect(model.listDays.count == 1)
        #expect(model.reloadError == ProductivityError.offline.message)
        service.failUpcoming = false
        await model.load()
        #expect(model.reloadError == nil)
    }

    @Test func aSlowOlderLoadDoesNotOverwriteANewerOne() async {
        let service = UpcomingStubService()
        service.days = [day(1, routines: ["Old"])]
        service.holdFirstUpcoming = true
        let model = UpcomingModel(service: service)
        let older = Task { await model.load() }
        while service.held == nil { await Task.yield() }
        service.days = [day(1, routines: ["New"])]
        await model.load()
        service.held?.resume()
        await older.value
        #expect(model.days.first?.routines == ["New"])
    }

    @Test func aDoubleTapCompletesATaskOnce() async {
        let service = UpcomingStubService()
        let model = UpcomingModel(service: service)
        let task = ProdTask(id: "t1", title: "Due thing")
        service.holdCompletion = true
        let first = Task { await model.complete(task) }
        while service.heldCompletion == nil { await Task.yield() }
        service.holdCompletion = false
        await model.complete(task) // the second tap, while the first is still in flight
        service.heldCompletion?.resume()
        await first.value
        #expect(service.completed == ["t1"])
        #expect(model.completing.isEmpty)
    }

    @Test func aCheckOlderThanTwoRefreshesIsStale() async {
        let service = UpcomingStubService()
        let checked = Date()
        service.checkedAt = checked
        var now = checked
        let model = UpcomingModel(service: service, now: { now }, refreshSeconds: 60)
        await model.load()
        #expect(!model.isStale)
        now = checked.addingTimeInterval(121)
        #expect(model.isStale)
        now = checked.addingTimeInterval(2 * 86_400)
        #expect(model.checkedText?.hasPrefix("Next 14 days. Checked ") == true)
        #expect(model.checkedText?.contains(ProdFormat.day(checked)) == true)
    }

    @Test func tappingAnEmptyStripDayScrollsToTheNextDayWithRows() async {
        let model = await loadedModel()
        #expect(model.scrollTarget(for: model.stripDays[1]) == model.listDays[1].date)
        #expect(model.scrollTarget(for: model.stripDays[13]) == model.listDays.last?.date)
    }

    @Test func completedDueTaskIsNotOpen() {
        let done = ProdTask(id: "t2", title: "Done", doneAt: Date())
        let open = day(3, due: [done])
        #expect(UpcomingLogic.openDue(open).isEmpty)
        #expect(UpcomingLogic.countsText(open).isEmpty)
    }
}

/// Only the calls Upcoming makes do anything; the rest fail.
@MainActor
private final class UpcomingStubService: ProductivityService {
    var days: [ProdDay] = []
    var checkedAt = Date()
    var failUpcoming = false
    var holdFirstUpcoming = false
    var held: CheckedContinuation<Void, Never>?
    var completed: [String] = []
    var holdCompletion = false
    var heldCompletion: CheckedContinuation<Void, Never>?
    private var upcomingCalls = 0

    func upcoming() async throws -> [ProdDay] {
        upcomingCalls += 1
        let answer = days
        if holdFirstUpcoming, upcomingCalls == 1 {
            await withCheckedContinuation { held = $0 }
        }
        if failUpcoming { throw ProductivityError.offline }
        return answer
    }
    func today() async throws -> ProdToday {
        ProdToday(date: checkedAt, checkedAt: checkedAt, proposals: [], events: [], tasks: [])
    }
    func completeTask(id: String) async throws {
        if holdCompletion { await withCheckedContinuation { heldCompletion = $0 } }
        completed.append(id)
    }

    private var unused: ProductivityError { .notFound }
    func tasks() async throws -> [ProdTask] { throw unused }
    func pendingProposals() async throws -> [ProdProposal] { throw unused }
    func proposal(id: String) async throws -> ProdProposal { throw unused }
    func approve(id: String, argsHash: String) async throws -> ProdProposal.State { throw unused }
    func discard(id: String) async throws { throw unused }
    func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal { throw unused }
    func addTask(title: String, clientId: UUID) async throws -> ProdTask { throw unused }
    func toolsServers() async throws -> [ToolsServer] { throw unused }
    func saveRules(serverId: String, tools: [ProdTool]) async throws { throw unused }
    func setDefault(serverId: String, enabled: Bool) async throws -> Bool { enabled }
    func startSession(serverIds: [String], shell: Bool) async throws -> String { throw unused }
    func routines() async throws -> [ProdRoutine] { throw unused }
    func routine(id: String) async throws -> ProdRoutine { throw unused }
    func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine { throw unused }
    func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine { throw unused }
    func deleteRoutine(id: String) async throws { throw unused }
    func templates() async throws -> [ProdTemplate] { throw unused }
    func draftRoutine(description: String) async throws -> ProdRoutine { throw unused }
    func rehearse(routineId: String) async throws -> ProdRehearsal { throw unused }
    func files(routineId: String) async throws -> ProdRoutineFiles { throw unused }
    func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles { throw unused }
}
