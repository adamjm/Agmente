import XCTest
import ACPClient
@testable import ACPCode

/// The schedule words and checks for each kind (D-169). Pure; no gateway.
final class RoutineScheduleWordsTests: XCTestCase {
    func testWeeklySummaryKeepsTheOldWords() {
        let s = GatewayRoutineSchedule(days: [1, 2, 3, 4, 5], times: ["07:00"])
        XCTAssertEqual(RoutineScheduleWords.summary(s), "Weekdays at 07:00")
    }

    func testIntervalSentenceSaysWhatItMeans() {
        let s = GatewayRoutineSchedule(interval: 120, days: [1, 2, 3, 4, 5], from: "08:00", to: "18:00")
        XCTAssertEqual(RoutineScheduleWords.summary(s), "Every 2 hours from 08:00 to 18:00, Weekdays")
        XCTAssertEqual(RoutineScheduleWords.meaning(s), "It runs every 2 hours between 08:00 and 18:00 on weekdays.")
    }

    func testMonthlyAndOnceSummaries() {
        let monthly = GatewayRoutineSchedule(monthDays: [1, -1], times: ["09:00"])
        XCTAssertEqual(RoutineScheduleWords.summary(monthly), "On day 1 and the last day at 09:00")
        let once = GatewayRoutineSchedule(date: "2027-01-04", time: "09:30")
        XCTAssertEqual(RoutineScheduleWords.summary(once), "Once on 2027-01-04 at 09:30")
        XCTAssertTrue(RoutineScheduleWords.meaning(once).contains("turns itself off"))
    }

    func testUnknownKindIsSetOnTheMac() {
        let s = try! GatewayRoutineSchedule(gatewayValue: .object(["kind": .string("yearly")]))
        XCTAssertEqual(RoutineScheduleWords.summary(s), "Set on the Mac")
        XCTAssertNotNil(RoutineScheduleWords.problem(s))
    }

    func testProblemsForEachKind() {
        XCTAssertNil(RoutineScheduleWords.problem(GatewayRoutineSchedule(interval: 15, days: [1], from: "07:00", to: "08:00")))
        XCTAssertNotNil(RoutineScheduleWords.problem(GatewayRoutineSchedule(interval: 14, days: [1], from: "07:00", to: "08:00")))
        XCTAssertNotNil(RoutineScheduleWords.problem(GatewayRoutineSchedule(interval: 60, days: [1], from: "09:00", to: "08:00")))
        XCTAssertNotNil(RoutineScheduleWords.problem(GatewayRoutineSchedule(monthDays: [0], times: ["09:00"])))
        XCTAssertNil(RoutineScheduleWords.problem(GatewayRoutineSchedule(monthDays: [-1], times: ["09:00"])))
        XCTAssertNotNil(RoutineScheduleWords.problem(GatewayRoutineSchedule(date: "2027-02-30", time: "09:00")))
        XCTAssertNil(RoutineScheduleWords.problem(GatewayRoutineSchedule(date: "2028-02-29", time: "09:00")))
    }
}
