import XCTest
import ACPClient
@testable import ACPCode

final class AreaRulesTests: XCTestCase {
    func testApprovalsAreSplitByAreaAndNoneIsLost() {
        let ids = ["code1", "ws", "unknown", "ws"]
        XCTAssertEqual(AreaRules.codeApprovalCount(ids, workspace: ["ws"]), 2)
        XCTAssertEqual(AreaRules.workspaceApprovalCount(ids, workspace: ["ws"]), 2)
    }

    func testWithoutAWorkspaceEverythingIsCode() {
        XCTAssertEqual(AreaRules.codeApprovalCount(["a", "b"], workspace: []), 2)
    }

    @MainActor
    func testResetReturnsToCodeAndForgetsCounts() async {
        let model = ProductivityAreaModel()
        model.area = .productivity
        await model.refresh(service: nil)
        XCTAssertEqual(model.area, .code)
        XCTAssertNil(model.pendingProposals)
        XCTAssertNil(model.failedRoutines)
    }
}
