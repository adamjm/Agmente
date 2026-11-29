import XCTest
import ACP
@testable import ACPCode
import ACPClient

// Per-session auto-approve in the app (D-128, sub-task 5): the new-session choice, the header label rule and the
// session copy the model keeps. The gateway calls are the wire's concern; these tests check the app's rules.

private let autoBob = GatewayRunner(id: "bob", name: "Bob")
private let autoClaude = GatewayRunner(id: "claude", name: "Claude Code")
private let autoProject = GatewayProject(id: "p1", name: "Site", path: "/srv/site", autoApprove: false)

final class GatewayAutoApproveChoiceTests: XCTestCase {
    func testUseProjectSendsInherit() {
        XCTAssertNil(GatewayAutoApproveChoice.useProject.value, "inherit is nil on the wire")
    }

    func testOnSendsTrueAndOffSendsFalse() {
        XCTAssertEqual(GatewayAutoApproveChoice.on.value, true)
        XCTAssertEqual(GatewayAutoApproveChoice.off.value, false)
    }

    func testOnNeedsConfirmationAndTheOthersDo() {
        XCTAssertTrue(GatewayAutoApproveChoice.on.needsConfirmation)
        XCTAssertFalse(GatewayAutoApproveChoice.off.needsConfirmation)
        XCTAssertFalse(GatewayAutoApproveChoice.useProject.needsConfirmation)
    }

    func testEveryChoiceHasADistinctTitle() {
        let titles = GatewayAutoApproveChoice.allCases.map(\.title)
        XCTAssertEqual(Set(titles).count, titles.count)
        XCTAssertEqual(GatewayAutoApproveChoice.useProject.title, "Use project setting")
    }

    func testEffectiveLabelFollowsTheSessionThenTheProject() {
        XCTAssertEqual(GatewayAutoApproveChoice.effectiveLabel(sessionSetting: true, projectOn: false), "Auto-approve on")
        XCTAssertEqual(GatewayAutoApproveChoice.effectiveLabel(sessionSetting: false, projectOn: true), "Auto-approve off", "a session off wins over a project on")
        XCTAssertEqual(GatewayAutoApproveChoice.effectiveLabel(sessionSetting: nil, projectOn: true), "Auto-approve on", "inherit follows the project on")
        XCTAssertEqual(GatewayAutoApproveChoice.effectiveLabel(sessionSetting: nil, projectOn: false), "Auto-approve off", "inherit follows the project off")
    }
}

final class GatewayNewSessionAutoApproveStateTests: XCTestCase {
    func testTheDefaultChoiceSendsInheritWithNoRunnerChange() {
        let state = GatewayNewSessionRunnerState(runners: [autoBob, autoClaude], defaultRunner: "bob", project: autoProject)
        let choice = state.choice(autoApprove: .useProject)
        XCTAssertNil(choice.autoApprove)
        XCTAssertNil(choice.runner, "the project's own runner is not named")
        XCTAssertFalse(choice.worktree)
    }

    func testOnAndOffCarryThroughTheChoice() {
        let state = GatewayNewSessionRunnerState(runners: [autoBob, autoClaude], defaultRunner: "bob", project: autoProject)
        XCTAssertEqual(state.choice(autoApprove: .on).autoApprove, true)
        XCTAssertEqual(state.choice(autoApprove: .off).autoApprove, false)
    }

    func testTheAutoApproveChoiceIsIndependentOfTheRunner() {
        var state = GatewayNewSessionRunnerState(runners: [autoBob, autoClaude], defaultRunner: "bob", project: autoProject)
        state.select(runner: "claude")
        let choice = state.choice(autoApprove: .on)
        XCTAssertEqual(choice.runner, "claude")
        XCTAssertEqual(choice.autoApprove, true, "choosing a runner does not reset auto-approve")
    }

    func testAnOldGatewayWithOneRunnerStillCarriesAutoApprove() {
        let state = GatewayNewSessionRunnerState(runners: [autoBob], defaultRunner: "bob", project: autoProject)
        XCTAssertFalse(state.offersRunner)
        XCTAssertEqual(state.choice(autoApprove: .on).autoApprove, true)
    }
}

final class GatewaySessionWithAutoApproveTests: XCTestCase {
    private let session = GatewaySession(sessionId: "s1", projectId: "p1", title: "T", status: .idle,
                                         lastActivity: "2026-01-01T00:00:00.000Z", headSeq: 3, unread: 1,
                                         stalled: nil, runner: "bob", autoApprove: nil)

    func testSettingOnKeepsEveryOtherFieldAndNothingElse() {
        let on = session.withAutoApprove(true)
        XCTAssertEqual(on.autoApprove, true)
        XCTAssertEqual(on.sessionId, "s1")
        XCTAssertEqual(on.projectId, "p1")
        XCTAssertEqual(on.title, "T")
        XCTAssertEqual(on.headSeq, 3)
        XCTAssertEqual(on.unread, 1)
        XCTAssertEqual(on.runner, "bob")
    }

    func testClearingBackToInheritIsNil() {
        XCTAssertNil(session.withAutoApprove(true).withAutoApprove(nil).autoApprove)
    }
}
