import SwiftUI
import XCTest
@testable import ACPCode

/// A routine's own dates and times are shown in the routine's zone, not the phone's and not the
/// zone Today, Upcoming and Tasks use. The zone travels on the routine value, so nothing global changes.
final class ProductivityRoutineZoneTests: XCTestCase {
    /// A zone that is not the machine's, so a test that formats in the phone zone by mistake fails.
    private var awayZone: TimeZone {
        TimeZone(identifier: TimeZone.current.identifier == "Pacific/Auckland" ? "America/Santiago" : "Pacific/Auckland")!
    }

    private var utc: TimeZone { TimeZone(identifier: "UTC")! }

    private func utcDate(_ day: Int, _ hour: Int, _ minute: Int = 0) -> Date {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = utc
        return calendar.date(from: DateComponents(year: 2026, month: 12, day: day, hour: hour, minute: minute))!
    }

    private func routine(zone: TimeZone, days: Set<Int>, times: [String], runs: [ProdRun] = []) -> ProdRoutine {
        ProdRoutine(id: "r1", name: "Morning review", scheduleText: "", days: days, times: times, isEnabled: true,
                    pausedReason: nil, nextRun: nil, lastRuns: [], problem: nil, signInHelp: nil, serverIds: [],
                    runs: runs, timeZone: zone)
    }

    func testRoutineTimeFormatsInTheRoutinesZone() {
        // The clock in the routine's zone equals the UTC clock shifted by that zone's offset.
        let instant = utcDate(24, 12)
        let offset = TimeInterval(awayZone.secondsFromGMT(for: instant))
        XCTAssertEqual(ProdFormat.time(instant, in: awayZone),
                       ProdFormat.time(instant.addingTimeInterval(offset), in: utc))
    }

    func testNextRunWordingUsesTheRoutinesZoneForTheDay() {
        // 23:30 UTC on 24 Dec is already 25 Dec in Auckland. A run at 08:00 Auckland is then "today".
        let auckland = TimeZone(identifier: "Pacific/Auckland")!
        let now = utcDate(24, 23, 30)
        let nextRun = utcDate(24, 19)   // 08:00 on 25 Dec in Auckland
        let text = RoutineScheduleRules.nextRunText(nextRun, now: now, zone: auckland)
        XCTAssertTrue(text.hasPrefix("Next run today"), text)
    }

    func testNextRunNamesTheZoneOnlyWhenItDiffersFromThePhone() {
        let now = utcDate(24, 9)
        let nextRun = utcDate(25, 7)
        let away = RoutineScheduleRules.nextRunText(nextRun, now: now, zone: awayZone)
        XCTAssertTrue(away.contains(", in "), away)
        XCTAssertTrue(away.hasSuffix("time"), away)
        let home = RoutineScheduleRules.nextRunText(nextRun, now: now, zone: .current)
        XCTAssertFalse(home.contains(", in "), home)
    }

    func testRoutineCalendarUsesItsOwnZone() {
        let calendar = RoutineWeek.calendar(for: routine(zone: awayZone, days: [5], times: ["08:00"]))
        XCTAssertEqual(calendar.timeZone, awayZone)
    }

    func testWeekCellFindsARunOnTheDayInTheRoutinesZone() {
        // 19:00 UTC on 24 Dec is 08:00 on Friday 25 Dec in Auckland, which is a Friday in that zone only.
        let auckland = TimeZone(identifier: "Pacific/Auckland")!
        let started = utcDate(24, 19)
        let run = ProdRun(id: "run-1", mark: .done, started: started)
        let item = routine(zone: auckland, days: [5], times: ["08:00"], runs: [run])
        let calendar = RoutineWeek.calendar(for: item)
        let now = utcDate(24, 23, 30)
        let fridayInAuckland = calendar.startOfDay(for: started)
        XCTAssertEqual(RoutineWeek.cell(item, day: fridayInAuckland, now: now, calendar: calendar),
                       .run(.done, id: "run-1"))
    }

    // MARK: week grid columns

    func testAColumnIsTheSameDateInEveryRowsZone() {
        // Sunday evening in London is already Monday in Auckland. The columns must not shift a week.
        let london = ProdFormat.calendar(in: TimeZone(identifier: "Europe/London")!)
        let auckland = ProdFormat.calendar(in: TimeZone(identifier: "Pacific/Auckland")!)
        let santiago = ProdFormat.calendar(in: TimeZone(identifier: "America/Santiago")!)
        let columns = RoutineWeek.days(containing: utcDate(27, 20), calendar: london)
        for target in [auckland, santiago] {
            for column in columns {
                let day = RoutineWeek.day(matching: column, from: london, in: target)
                XCTAssertEqual(target.dateComponents([.year, .month, .day], from: day),
                               london.dateComponents([.year, .month, .day], from: column))
                XCTAssertEqual(day, target.startOfDay(for: day))
            }
        }
    }

    func testHeaderZoneIsTheRoutinesZone() {
        XCTAssertEqual(RoutineWeek.headerZone([routine(zone: awayZone, days: [], times: [])]), awayZone)
        XCTAssertEqual(RoutineWeek.headerZone([]), ProdFormat.timeZone)
    }

    // MARK: schedule editor

    func testEveryWallClockTimeSurvivesTheEditor() {
        // Times a DST gap skips (02:30 and the like) included.
        for minute in stride(from: 0, to: 24 * 60, by: 15) {
            let text = String(format: "%02d:%02d", minute / 60, minute % 60)
            let date = RoutineScheduleRules.date(for: text)
            XCTAssertEqual(date.map(RoutineScheduleRules.string(for:)), text)
        }
        let zone = RoutineScheduleRules.editorCalendar.timeZone
        XCTAssertEqual(zone.secondsFromGMT(), 0)
        XCTAssertNil(zone.nextDaylightSavingTimeTransition)
    }

    /// 08:00 on 26 December in Sydney is still the 25th in the editor's own calendar.
    @MainActor
    func testANewOnceDateIsTodayWhereTheRoutineRuns() throws {
        let sydney = try XCTUnwrap(TimeZone(identifier: "Australia/Sydney"))
        let now = try XCTUnwrap(ISO8601DateFormatter().date(from: "2026-12-25T21:00:00Z"))
        let shown = RoutineScheduleEditor.today(in: sydney, now: now)
        XCTAssertEqual(RoutineScheduleRules.editorCalendar.component(.day, from: shown), 26)
        XCTAssertTrue(RoutineScheduleEditor.gaps(including: 45).contains(45), "a gap set on the Mac is shown, not blank")
    }

    @MainActor
    func testTheEditorsPickerShowsTheStoredWallClock() async throws {
        let routine = ProdRoutine(id: "r1", name: "Check", scheduleText: "", days: [1], times: ["02:30"],
                                  isEnabled: true, pausedReason: nil, nextRun: nil, lastRuns: [], problem: nil,
                                  signInHelp: nil, serverIds: [], timeZone: awayZone)
        let editor = RoutineScheduleEditor(routine: routine) { _ in true }
        let host = UIHostingController(rootView: editor)
        let window = UIWindow(frame: CGRect(x: 0, y: 0, width: 402, height: 874))
        window.rootViewController = host
        window.makeKeyAndVisible()
        defer { window.isHidden = true }
        var picker: UIDatePicker?
        for _ in 0..<40 where picker == nil {
            try await Task.sleep(nanoseconds: 50_000_000)
            // A simulator left in landscape turns the window, and a list builds no row below the fold.
            window.frame = CGRect(x: 0, y: 0, width: 402, height: 874)
            window.layoutIfNeeded()
            picker = Self.firstDatePicker(in: window)
        }
        let found = try XCTUnwrap(picker)
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = found.timeZone ?? found.calendar.timeZone
        let parts = calendar.dateComponents([.hour, .minute], from: found.date)
        XCTAssertEqual(parts.hour, 2)
        XCTAssertEqual(parts.minute, 30)
    }

    private static func firstDatePicker(in view: UIView) -> UIDatePicker? {
        if let picker = view as? UIDatePicker { return picker }
        return view.subviews.lazy.compactMap(firstDatePicker(in:)).first
    }

    // MARK: next run on the list

    @MainActor
    func testTheListsNextRunNamesAnotherZone() async {
        let service = SampleProductivityService()
        let model = RoutinesModel(service: service, gate: OpenProductivityGate())
        await model.load()
        XCTAssertFalse(model.nextRunText?.hasSuffix(" time") ?? true, model.nextRunText ?? "nil")
        for var item in (try? await service.routines()) ?? [] {
            item.timeZone = awayZone
            _ = try? await service.saveRoutine(item)
        }
        await model.load()
        XCTAssertTrue(model.nextRunText?.hasSuffix(", \(ProdFormat.zoneName(awayZone)) time") ?? false,
                      model.nextRunText ?? "nil")
    }
}
