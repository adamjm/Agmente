import XCTest
import ACPClient
@testable import ACPCode

/// Which projects offer their skills (goals plan 23.2, part B).
final class BobSkillsRuleTests: XCTestCase {
    private let runners = [GatewayRunner(id: "bob", name: "IBM Bob"), GatewayRunner(id: "omp-chat", name: "oh-my-pi")]

    func testBobRunnerByIdOrNameOffersSkills() {
        XCTAssertTrue(BobSkillsRule.offersSkills(projectRunner: "bob", runners: runners))
        XCTAssertTrue(BobSkillsRule.offersSkills(projectRunner: "BOB-2", runners: []))
        XCTAssertTrue(BobSkillsRule.offersSkills(projectRunner: "agent-1", runners: [GatewayRunner(id: "agent-1", name: "Bob Shell")]))
    }

    func testOtherRunnersAndNoRunnerDoNotOfferSkills() {
        XCTAssertFalse(BobSkillsRule.offersSkills(projectRunner: "omp-chat", runners: runners))
        XCTAssertFalse(BobSkillsRule.offersSkills(projectRunner: nil, runners: runners))
        XCTAssertFalse(BobSkillsRule.offersSkills(projectRunner: "", runners: runners))
    }
}
