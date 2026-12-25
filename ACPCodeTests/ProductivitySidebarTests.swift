import XCTest
@testable import ACPCode

/// The time text of a sidebar row (PLAN 11.4): a time today, a weekday within the last six days, a day and month
/// from seven days back. Fixed calendar and clock; the expected strings come from the same system formatters.
final class ProductivitySidebarTests: XCTestCase {
    private let calendar: Calendar = {
        var c = Calendar(identifier: .gregorian)
        c.timeZone = TimeZone(identifier: "UTC")!
        return c
    }()
    private let now = Date(timeIntervalSince1970: 1_800_000_000)

    private func daysAgo(_ days: Int) -> Date {
        now.addingTimeInterval(-Double(days) * 86_400)
    }

    func testATimeFromTodayShowsOnlyTheTime() {
        let date = now.addingTimeInterval(-60)
        let text = SidebarTimeText.text(date, now: now, calendar: calendar)
        XCTAssertEqual(text, date.formatted(date: .omitted, time: .shortened))
    }

    func testThreeDaysAgoShowsTheWeekday() {
        let date = daysAgo(3)
        XCTAssertEqual(SidebarTimeText.text(date, now: now, calendar: calendar),
                       date.formatted(.dateTime.weekday(.wide)))
    }

    func testSixDaysAgoIsStillTheWeekday() {
        let date = daysAgo(6)
        XCTAssertEqual(SidebarTimeText.text(date, now: now, calendar: calendar),
                       date.formatted(.dateTime.weekday(.wide)))
    }

    func testSevenDaysAgoShowsTheDayAndMonth() {
        let date = daysAgo(7)
        XCTAssertEqual(SidebarTimeText.text(date, now: now, calendar: calendar),
                       date.formatted(.dateTime.day().month(.wide)))
    }

    func testAWeekOrMoreBackNeverShowsAWeekdayOnly() {
        let date = daysAgo(40)
        let text = SidebarTimeText.text(date, now: now, calendar: calendar)
        XCTAssertEqual(text, date.formatted(.dateTime.day().month(.wide)))
        XCTAssertNotEqual(text, date.formatted(.dateTime.weekday(.wide)))
    }
}
