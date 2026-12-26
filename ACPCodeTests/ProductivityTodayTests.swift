import Foundation
import Testing
@testable import ACPCode

// Plan 6.1 (Today): model logic against SampleProductivityService, and the row labels as pure functions.
// The clock is fixed at 09:00 today so that the sample's approvals (expiring at 14:00 and 19:00) are live.

private final class TestClock {
    var now: Date
    init(_ now: Date) { self.now = now }
}

private func nineAM() -> Date {
    Calendar.current.date(bySettingHour: 9, minute: 0, second: 0, of: Date())!
}

@MainActor
struct TodayModelTests {
    @Test func morningAndAfternoonTimesAreTold_apart() {
        let two = Calendar.current.date(bySettingHour: 2, minute: 0, second: 0, of: Date())!
        let fourteen = Calendar.current.date(bySettingHour: 14, minute: 0, second: 0, of: Date())!
        #expect(ProdFormat.time(two) != ProdFormat.time(fourteen))
    }

    @Test func loadReadsTheSampleDay() async {
        let now = nineAM()
        let model = TodayModel(service: SampleProductivityService(now: now), now: { now })
        #expect(model.loadState == .idle)
        await model.load()
        #expect(model.loadState == .loaded)
        #expect(model.today != nil)
        #expect(model.errorMessage == nil)
        #expect(model.isOffline == false)
    }

    @Test func approvalsAreThePendingOnesNotYetExpired() async {
        let now = nineAM()
        let model = TodayModel(service: SampleProductivityService(now: now), now: { now })
        await model.load()
        #expect(model.approvals.map(\.id) == ["p1", "p2", "p3"])
        #expect(model.visibleApprovals.count == 3)
        #expect(model.hiddenApprovalCount == 0)
    }

    @Test func approvalsPastTheirExpiryLeaveTheList() async {
        let morning = nineAM()
        let evening = Calendar.current.date(bySettingHour: 20, minute: 0, second: 0, of: morning)!
        let clock = TestClock(morning)
        let model = TodayModel(service: SampleProductivityService(now: morning), now: { clock.now })
        await model.load()
        clock.now = evening
        #expect(model.approvals.isEmpty)
    }

    @Test func dayItemsAreInTimeOrderWithTasksAtTheirDueTime() async {
        let now = nineAM()
        let model = TodayModel(service: SampleProductivityService(now: now), now: { now })
        await model.load()
        // Stand-up 09:30, task Renew passport 11:00, Dentist 14:00, Design sync 14:30, task Send expenses 17:00.
        let ids = model.dayItems.map(\.id)
        #expect(ids == ["event-e1", "task-t1", "event-e2", "event-e3", "task-t2"])
    }

    @Test func doneTasksAreNotOpen() async {
        let now = nineAM()
        let model = TodayModel(service: SampleProductivityService(now: now), now: { now })
        await model.load()
        // Water the plants is done and must not appear.
        #expect(model.openTasks.map(\.id) == ["t1", "t2"])
    }

    @Test func completingATaskReadsTheDayAgain() async {
        let now = nineAM()
        let model = TodayModel(service: SampleProductivityService(now: now), now: { now })
        await model.load()
        await model.completeTask(id: "t1")
        #expect(model.openTasks.map(\.id) == ["t2"])
    }

    @Test func freshAnswerIsNotStale() async {
        let now = nineAM()
        let model = TodayModel(service: SampleProductivityService(now: now), now: { now }, refreshSeconds: 900)
        await model.load()
        #expect(model.isStale == false)
    }

    @Test func answerOlderThanTwiceTheRefreshIntervalIsStale() async {
        let now = nineAM()
        let clock = TestClock(now)
        let model = TodayModel(service: SampleProductivityService(now: now), now: { clock.now }, refreshSeconds: 900)
        await model.load()
        clock.now = now.addingTimeInterval(1801)
        #expect(model.isStale == true)
    }

    @Test func approvalThatExpiredWhileOnScreenSetsTheNotice() async {
        let morning = nineAM()
        let afternoon = Calendar.current.date(bySettingHour: 15, minute: 0, second: 0, of: morning)!
        let clock = TestClock(morning)
        let service = SampleProductivityService(now: morning)
        let model = TodayModel(service: service, now: { clock.now })
        await model.load()
        // p2 expires at 14:00. Nobody answers it and the clock passes its expiry.
        clock.now = afternoon
        await model.load()
        #expect(model.expiredNotice == "Expired. Nothing was sent.")
        model.dismissExpiredNotice()
        #expect(model.expiredNotice == nil)
    }

    @Test func approvalAnsweredElsewhereDoesNotClaimNothingWasSent() async throws {
        let morning = nineAM()
        let clock = TestClock(morning)
        let service = SampleProductivityService(now: morning)
        let model = TodayModel(service: service, now: { clock.now })
        await model.load()
        _ = try await service.approve(id: "p2", argsHash: "h2")
        clock.now = morning.addingTimeInterval(6 * 3600)
        await model.load()
        #expect(model.expiredNotice == nil)
    }

    @Test func tickNoticesAnApprovalThatExpiredOnScreen() async {
        let morning = nineAM()
        let clock = TestClock(morning)
        let model = TodayModel(service: SampleProductivityService(now: morning), now: { clock.now })
        await model.load()
        await model.tick()
        #expect(model.expiredNotice == nil)
        clock.now = morning.addingTimeInterval(6 * 3600)
        await model.tick()
        #expect(model.expiredNotice == "Expired. Nothing was sent.")
        #expect(model.approvals.map(\.id) == ["p1", "p3"])
    }

    @Test func showAllIsOnlyNeededAboveTheLimit() {
        let model = TodayModel(service: SampleProductivityService(now: nineAM()), now: nineAM)
        #expect(TodayModel.approvalPreviewLimit == 5)
        #expect(model.visibleApprovals.isEmpty)
        model.showAllApprovals()
        #expect(model.showsAllApprovals == true)
    }
}

@MainActor
struct ProductivityComposerModelTests {
    @Test func emptyDraftCannotStartOrAddAnything() {
        let model = ProductivityComposerModel(service: SampleProductivityService(now: nineAM()))
        model.draft = "   \n "
        #expect(model.canStart == false)
        #expect(model.canAddTask == false)
    }

    @Test func startingASessionUsesTheTrimmedText() async {
        let service = SampleProductivityService(now: nineAM())
        let model = ProductivityComposerModel(service: service)
        model.draft = "  Plan Thursday  "
        #expect(model.canStart == true)
        let started = await model.startSession()
        #expect(started == ProductivityComposerModel.StartedSession(sessionId: "sample-session", prompt: "Plan Thursday"))
        #expect(model.draft == "")
        #expect(service.sentPrompts == ["Plan Thursday"])
        // Only the servers the New session screen would switch on: not the unreachable one, not the unreviewed one.
        #expect(service.startedSessions == [["mail", "calendar"]])
    }

    @Test func aTextThatWasNotSentIsKeptAndGoesToTheSameSession() async {
        let service = SampleProductivityService(now: nineAM())
        let model = ProductivityComposerModel(service: service)
        model.draft = "Plan Thursday"
        service.sendPromptError = ProductivityError.refused("Your message wasn't sent.")
        #expect(await model.startSession() == nil)
        #expect(model.draft == "Plan Thursday")
        #expect(model.errorMessage == "Your message wasn't sent.")
        #expect(model.isStarting == false)

        service.sendPromptError = nil
        #expect(await model.startSession()?.sessionId == "sample-session")
        #expect(service.startedSessions.count == 1)
        #expect(service.sentPrompts == ["Plan Thursday"])
        #expect(model.errorMessage == nil)

        model.draft = "Another"
        _ = await model.startSession()
        #expect(service.startedSessions.count == 2)
    }

    @Test func aScreenThatCannotStartASessionKeepsTheDraft() {
        let model = ProductivityComposerModel(service: SampleProductivityService(now: nineAM()))
        model.draft = "Plan Thursday"
        model.reportCannotStart()
        #expect(model.draft == "Plan Thursday")
        #expect(model.errorMessage != nil)
    }

    @Test func addingATaskClearsTheDraft() async {
        let model = ProductivityComposerModel(service: SampleProductivityService(now: nineAM()))
        model.draft = "Book the room"
        let task = await model.addTask()
        #expect(task?.title == "Book the room")
        #expect(model.draft == "")
        #expect(model.errorMessage == nil)
    }
}

struct TodayRowsLabelTests {
    private let base = Date(timeIntervalSince1970: 1_800_000_000)

    @Test func approvalLabelNamesKindTitleAndSummary() {
        let proposal = ProdProposal(id: "p1", kind: "email", title: "Reply to Priya Nair",
                                    summary: "She needs a call time by noon", toolName: "send_message",
                                    verb: .sendReply, arguments: [], argsHash: "h", whatRuns: "",
                                    expires: base)
        // The arguments are read out first; the note is labelled as the assistant's and never stands in for them.
        #expect(TodayRows.approvalLabel(proposal) == "Needs approval, email, Reply to Priya Nair, Arguments are not loaded. Open it to see them., Assistant's note: She needs a call time by noon")
        #expect(TodayRows.approvalGlyph(kind: "email") == "envelope")
    }

    @Test func approvalLabelOmitsAnEmptySummary() {
        let proposal = ProdProposal(id: "p9", kind: "calendar", title: "Move Design sync", summary: "",
                                    toolName: "update_event", verb: .moveEvent, arguments: [], argsHash: "h",
                                    whatRuns: "", expires: base)
        #expect(TodayRows.approvalLabel(proposal) == "Needs approval, calendar, Move Design sync, Arguments are not loaded. Open it to see them.")
    }

    @Test func approvalsHeadingCarriesTheCount() {
        #expect(TodayRows.approvalsHeading(count: 3) == "Needs approval, 3")
    }

    @Test func peopleAreJoinedWithAnd() {
        #expect(TodayRows.personList([]) == "")
        #expect(TodayRows.personList(["Lena"]) == "Lena")
        #expect(TodayRows.personList(["Lena", "Marco"]) == "Lena and Marco")
        #expect(TodayRows.personList(["Ana", "Ben", "Cy"]) == "Ana, Ben and Cy")
    }

    @Test func eventLabelSaysItClashes() {
        let start = base
        let event = ProdEvent(id: "e3", title: "Design sync", start: start, end: start.addingTimeInterval(2700),
                              detail: "", people: ["Lena", "Marco"], flags: [.clash])
        let expected = "\(ProdFormat.time(start)), Design sync, with Lena and Marco, clashes with another event"
        #expect(TodayRows.eventLabel(event) == expected)
    }

    @Test func eventLabelSaysAllDayAndNotSet() {
        var event = ProdEvent(id: "a", title: "Offsite", start: base, end: base, detail: "", isAllDay: true)
        event.isTentative = true
        #expect(TodayRows.eventLabel(event) == "All day, Offsite, not set")
    }

    @Test func eventSecondLineFallsBackToPeople() {
        let event = ProdEvent(id: "e", title: "Sync", start: base, end: base, detail: "", people: ["Lena"])
        #expect(TodayRows.eventSecondLine(event) == "With Lena")
    }

    @Test func taskLabelShowsTheNoteOrTheDueTime() {
        let withNote = ProdTask(id: "t1", title: "Prepare vendor questions", note: "Best before 11:00")
        #expect(TodayRows.taskLabel(withNote) == "Task, Prepare vendor questions, Best before 11:00")
        let withDue = ProdTask(id: "t2", title: "Send expenses", due: base)
        #expect(TodayRows.taskLabel(withDue) == "Task, Send expenses, due \(ProdFormat.time(base))")
        #expect(TodayRows.taskDoneLabel(withDue) == "Mark done, Send expenses")
    }

    @Test func daySummaryUsesSingularAndPlural() {
        #expect(TodayRows.daySummary(events: 3, tasks: 1) == "3 events, 1 task")
        #expect(TodayRows.daySummary(events: 1, tasks: 0) == "1 event, 0 tasks")
    }

    @Test func checkedLineSaysTodayYesterdayOrTheDay() {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(identifier: "UTC")!
        let now = calendar.date(from: DateComponents(year: 2026, month: 1, day: 12, hour: 9))!
        let today7 = calendar.date(from: DateComponents(year: 2026, month: 1, day: 12, hour: 7, minute: 2))!
        let yesterday = calendar.date(from: DateComponents(year: 2026, month: 1, day: 11, hour: 22, minute: 14))!
        let older = calendar.date(from: DateComponents(year: 2026, month: 1, day: 5, hour: 22, minute: 14))!
        #expect(TodayRows.checkedLine(checkedAt: today7, now: now, calendar: calendar)
                == "Checked at \(ProdFormat.time(today7))")
        #expect(TodayRows.checkedLine(checkedAt: yesterday, now: now, calendar: calendar)
                == "Checked yesterday at \(ProdFormat.time(yesterday))")
        #expect(TodayRows.checkedLine(checkedAt: older, now: now, calendar: calendar).hasPrefix("Checked "))
    }

    @Test func sourceErrorNamesTheSourceAndTheTime() {
        let error = ProdSourceError(source: "Calendar", message: "timeout")
        #expect(TodayRows.sourceErrorLine(error, checkedAt: base) == "Calendar didn't answer at \(ProdFormat.time(base))")
    }

    @Test func approvalRowCarriesItsLabel() {
        let proposal = ProdProposal(id: "p3", kind: "task", title: "Add 2 follow-up tasks", summary: "From notes",
                                    toolName: "create_task", verb: .addTasks, arguments: [], argsHash: "h",
                                    whatRuns: "", expires: base)
        let row = TodayApprovalRow(proposal)
        #expect(row.id == "p3")
        #expect(row.glyph == "checkmark.circle")
        #expect(row.accessibilityLabel == "Needs approval, task, Add 2 follow-up tasks, Arguments are not loaded. Open it to see them., Assistant's note: From notes")
        #expect(row.preview == "Arguments are not loaded. Open it to see them.")
        #expect(row.summary == "From notes")
    }
}
