import XCTest
@testable import ACPCode

/// The pure layout rules behind the iPad screens (plan 6.16 to 6.18).
final class ProductivityWideLayoutTests: XCTestCase {
    private var calendar: Calendar = {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(identifier: "UTC")!
        return calendar
    }()

    /// Tuesday 12 January 2027, 09:00 UTC.
    private var now: Date { date(12, 9) }

    private func date(_ day: Int, _ hour: Int, _ minute: Int = 0) -> Date {
        calendar.date(from: DateComponents(year: 2027, month: 1, day: day, hour: hour, minute: minute))!
    }

    private func event(_ id: String, _ start: Date, _ end: Date) -> ProdEvent {
        ProdEvent(id: id, title: id, start: start, end: end, detail: "")
    }

    // MARK: Day timeline

    func testHourRangeIsEightToEighteenAndGrowsToFit() {
        XCTAssertEqual(DayTimelineLayout.hours(events: [], calendar: calendar), 8...18)
        let early = event("a", date(12, 6, 30), date(12, 7))
        let late = event("b", date(12, 19), date(12, 20, 15))
        XCTAssertEqual(DayTimelineLayout.hours(events: [early, late], calendar: calendar), 6...21)
    }

    func testOverlappingEventsShareTheWidthAndOthersDoNot() {
        let blocks = DayTimelineLayout.blocks(events: [
            event("standup", date(12, 9, 30), date(12, 10)),
            event("dentist", date(12, 14), date(12, 15)),
            event("sync", date(12, 14, 30), date(12, 15, 15)),
        ], calendar: calendar)
        let byId = Dictionary(uniqueKeysWithValues: blocks.map { ($0.event.id, $0) })
        XCTAssertEqual(byId["standup"]?.lanes, 1)
        XCTAssertEqual(byId["dentist"]?.lane, 0)
        XCTAssertEqual(byId["dentist"]?.lanes, 2)
        XCTAssertEqual(byId["sync"]?.lane, 1)
        XCTAssertEqual(byId["sync"]?.lanes, 2)
        XCTAssertEqual(byId["sync"]?.startMinute, 14 * 60 + 30)
    }

    func testAllDayEventsAreNotBlocksAndAZeroLengthEventStillHasHeight() {
        var allDay = event("holiday", date(12, 0), date(13, 0))
        allDay.isAllDay = true
        let blocks = DayTimelineLayout.blocks(events: [allDay, event("ping", date(12, 9), date(12, 9))], calendar: calendar)
        XCTAssertEqual(blocks.map(\.event.id), ["ping"])
        XCTAssertEqual(blocks[0].endMinute, 9 * 60 + DayTimelineLayout.minimumMinutes)
    }

    // MARK: Upcoming columns

    func testColumnCountFollowsWidthBetweenThreeAndSeven() {
        XCTAssertEqual(UpcomingColumns.count(width: 300), 3)
        XCTAssertEqual(UpcomingColumns.count(width: 850), 5)
        XCTAssertEqual(UpcomingColumns.count(width: 4000), 7)
    }

    // MARK: Routine week

    private func routine(days: Set<Int>, times: [String], runs: [ProdRun] = [], enabled: Bool = true) -> ProdRoutine {
        ProdRoutine(id: "r", name: "r", scheduleText: "", days: days, times: times, isEnabled: enabled,
                    lastRuns: runs.map(\.mark), serverIds: [], runs: runs)
    }

    private func run(_ id: String, _ mark: ProdRunMark, _ started: Date) -> ProdRun {
        ProdRun(id: id, mark: mark, started: started)
    }

    func testWeekStartsOnMonday() {
        let days = RoutineWeek.days(containing: now, calendar: calendar)
        XCTAssertEqual(days.first, date(11, 0))
        XCTAssertEqual(days.count, 7)
    }

    func testADayWithTwoRunsShowsTheWorse() {
        let routine = routine(days: [1, 2], times: ["06:30", "12:00"],
                              runs: [run("1", .failed, date(11, 6, 30)), run("2", .done, date(11, 12))])
        XCTAssertEqual(RoutineWeek.cell(routine, day: date(11, 0), now: now, calendar: calendar),
                       .run(.failed, id: "1"))
    }

    func testFutureDaysShowTheFirstPlannedTimeOnScheduledDaysOnly() {
        let routine = routine(days: [1, 3], times: ["12:00", "06:30"])
        XCTAssertEqual(RoutineWeek.cell(routine, day: date(13, 0), now: now, calendar: calendar), .planned("06:30"))
        XCTAssertEqual(RoutineWeek.cell(routine, day: date(14, 0), now: now, calendar: calendar), .empty)
    }

    func testTodayShowsOnlyATimeStillToCome() {
        let routine = routine(days: [2], times: ["07:00", "12:00"])
        XCTAssertEqual(RoutineWeek.cell(routine, day: date(12, 0), now: now, calendar: calendar), .planned("12:00"))
        XCTAssertEqual(RoutineWeek.cell(routine, day: date(12, 0), now: date(12, 13), calendar: calendar), .empty)
    }

    func testAPastDayWithNoRunAndASwitchedOffRoutineShowNothing() {
        XCTAssertEqual(RoutineWeek.cell(routine(days: [1], times: ["07:00"]), day: date(11, 0), now: now, calendar: calendar), .empty)
        XCTAssertEqual(RoutineWeek.cell(routine(days: [3], times: ["07:00"], enabled: false),
                                        day: date(13, 0), now: now, calendar: calendar), .empty)
    }
}

/// A card on the wide Today screen may offer Approve only when it shows the whole action.
final class TodayApprovalCardFitTests: XCTestCase {
    private func proposal(_ values: [String]) -> ProdProposal {
        ProdProposal(id: "p", kind: "email", title: "t", summary: "", toolName: "send", verb: .sendReply,
                     arguments: values.enumerated().map { .init(key: "k\($0.offset)", value: $0.element) },
                     argsHash: "h", whatRuns: "Sends one email.", expires: .distantFuture)
    }

    func testAShortActionFitsAndALongOneDoesNot() {
        XCTAssertTrue(TodayApprovalCard.fitsInline(proposal(["a@example.com", "Hello"])))
        XCTAssertFalse(TodayApprovalCard.fitsInline(proposal([String(repeating: "x", count: 401)])))
        XCTAssertFalse(TodayApprovalCard.fitsInline(proposal(Array(repeating: "x", count: 7))))
        XCTAssertFalse(TodayApprovalCard.fitsInline(proposal([String(repeating: "\n", count: 11)])))
    }
}
