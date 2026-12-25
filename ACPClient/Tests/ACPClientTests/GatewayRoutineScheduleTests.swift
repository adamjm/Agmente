import XCTest
import ACP
@testable import ACPClient

/// Schedule kinds of a routine (D-169): the old weekly shape, the three new kinds, and an unknown kind that must
/// survive a save unchanged.
final class GatewayRoutineScheduleTests: XCTestCase {
    private func schedule(_ value: ACP.Value) throws -> GatewayRoutineSchedule {
        try GatewayRoutineSchedule(gatewayValue: value)
    }

    func testOldWeeklyShapeStillDecodesAsWeekly() throws {
        let s = try schedule(.object(["days": .array([.int(1), .int(2)]), "times": .array([.string("07:00")])]))
        XCTAssertEqual(s.kind, .weekly)
        XCTAssertEqual(s.days, [1, 2])
        XCTAssertEqual(s.times, ["07:00"])
    }

    func testIntervalMonthlyAndOnceDecode() throws {
        let interval = try schedule(.object([
            "kind": .string("interval"), "everyMinutes": .int(120), "days": .array([.int(1)]),
            "from": .string("08:00"), "to": .string("18:00"),
        ]))
        XCTAssertEqual(interval.kind, .interval)
        XCTAssertEqual(interval.everyMinutes, 120)
        XCTAssertEqual(interval.from, "08:00")
        XCTAssertEqual(interval.to, "18:00")

        let monthly = try schedule(.object([
            "kind": .string("monthly"), "monthDays": .array([.int(1), .int(-1)]), "times": .array([.string("09:00")]),
        ]))
        XCTAssertEqual(monthly.kind, .monthly)
        XCTAssertEqual(monthly.monthDays, [1, -1])

        let once = try schedule(.object(["kind": .string("once"), "date": .string("2027-01-04"), "time": .string("09:30")]))
        XCTAssertEqual(once.kind, .once)
        XCTAssertEqual(once.date, "2027-01-04")
        XCTAssertEqual(once.time, "09:30")
    }

    func testUnknownKindIsKeptAndSentBackUnchanged() throws {
        let raw: ACP.Value = .object(["kind": .string("yearly"), "dayOfYear": .int(12), "times": .array([.string("06:00")])])
        let s = try schedule(raw)
        XCTAssertEqual(s.kind, .unknown("yearly"))
        XCTAssertEqual(s.encoded, raw)
    }

    func testEncodingWeeklyKeepsTheOldShape() {
        let s = GatewayRoutineSchedule(days: [1, 2], times: ["07:00"])
        XCTAssertEqual(s.encoded, .object(["days": .array([.int(1), .int(2)]), "times": .array([.string("07:00")])]))
    }

    func testEncodingIntervalWritesItsFields() {
        let s = GatewayRoutineSchedule(interval: 90, days: [1, 3], from: "07:00", to: "21:00")
        XCTAssertEqual(s.encoded, .object([
            "kind": .string("interval"), "everyMinutes": .int(90), "days": .array([.int(1), .int(3)]),
            "from": .string("07:00"), "to": .string("21:00"),
        ]))
    }
}
