import XCTest
@testable import ACPCode

/// The home poll is tied to the foreground (goals plan 23.5, part F).
final class GatewayHomePollRuleTests: XCTestCase {
    func testKeyChangesWithTheForegroundState() {
        let active = GatewayHomePollRule.taskKey(base: "s1|true", isActive: true)
        let background = GatewayHomePollRule.taskKey(base: "s1|true", isActive: false)
        XCTAssertNotEqual(active, background)
        XCTAssertEqual(active, GatewayHomePollRule.taskKey(base: "s1|true", isActive: true))
    }

    func testKeyChangesWithTheServerToo() {
        XCTAssertNotEqual(GatewayHomePollRule.taskKey(base: "a", isActive: true),
                          GatewayHomePollRule.taskKey(base: "b", isActive: true))
    }

    func testIntervalStaysFifteenSeconds() {
        XCTAssertEqual(GatewayHomePollRule.intervalNanoseconds, 15_000_000_000)
    }
}
