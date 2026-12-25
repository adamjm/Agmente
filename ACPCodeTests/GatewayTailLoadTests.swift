import XCTest
@testable import ACPCode

/// The steps of "Load earlier messages" (goals plan 23.5, part D).
final class GatewayTailLoadTests: XCTestCase {
    func testAColdOpenLoadsFiveTurns() {
        XCTAssertEqual(GatewayTailLoad.turns(GatewayTailLoad.openTurns).tailTurns, 5)
    }

    func testEarlierGoesToTwentyThenAllThenStops() {
        let first = GatewayTailLoad.turns(5)
        let second = GatewayTailLoad.earlier(than: first)
        XCTAssertEqual(second, .turns(20))
        XCTAssertEqual(second?.tailTurns, 20)
        let third = GatewayTailLoad.earlier(than: second!)
        XCTAssertEqual(third, .all)
        XCTAssertNil(third?.tailTurns, "the whole log leaves tailTurns out")
        XCTAssertNil(GatewayTailLoad.earlier(than: .all))
    }
}
