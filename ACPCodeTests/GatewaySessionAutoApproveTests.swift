import XCTest
import ACP
@testable import ACPCode
@testable import ACPClient

// The session approval choice (simplify 5): "Ask me" or "Act without asking", for one session, never remembered.
// The project switch is gone. One Assistant: a runner with shellOf is never offered as an agent.

private let approvalProject = GatewayProject(id: "p1", name: "Site", path: "/srv/site")
private let approvalBob = GatewayRunner(id: "bob", name: "Bob")
private let approvalClaude = GatewayRunner(id: "claude", name: "Claude")

final class GatewayApprovalChoiceTests: XCTestCase {
    func testTheTwoChoicesAreAskMeAndActWithoutAsking() {
        XCTAssertEqual(GatewayApprovalChoice.allCases.map(\.title), ["Ask me", "Act without asking"])
    }

    func testOnlyActingWithoutAskingNeedsConfirmation() {
        XCTAssertTrue(GatewayApprovalChoice.actWithoutAsking.needsConfirmation)
        XCTAssertFalse(GatewayApprovalChoice.askMe.needsConfirmation)
        XCTAssertTrue(GatewayApprovalChoice.actWithoutAsking.isOn)
        XCTAssertFalse(GatewayApprovalChoice.askMe.isOn)
    }

    func testTheChoiceFollowsTheStoredSetting() {
        XCTAssertEqual(GatewayApprovalChoice.of(true), .actWithoutAsking)
        XCTAssertEqual(GatewayApprovalChoice.of(false), .askMe)
    }

    func testTheConfirmationSaysWhatItMeansAndNeverNamesAProject() {
        let text = GatewayApprovalChoice.confirmationTitle + " " + GatewayApprovalChoice.confirmationText
        XCTAssertTrue(text.contains("without asking you first"))
        XCTAssertFalse(text.lowercased().contains("project"))
        XCTAssertFalse(text.lowercased().contains("inherit"))
        XCTAssertFalse(GatewayApprovalChoice.allCases.map(\.title).joined().lowercased().contains("project"))
    }
}

final class GatewayNewSessionApprovalStateTests: XCTestCase {
    func testANewSessionStartsAtAskMe() {
        let state = GatewayNewSessionRunnerState(runners: [approvalBob, approvalClaude], defaultRunner: "bob", project: approvalProject)
        let choice = state.choice()
        XCTAssertFalse(choice.autoApprove, "ask me is what a new session sends")
        XCTAssertNil(choice.runner, "the project's own runner is not named")
        XCTAssertFalse(choice.worktree)
    }

    func testActingWithoutAskingCarriesThroughTheChoice() {
        let state = GatewayNewSessionRunnerState(runners: [approvalBob, approvalClaude], defaultRunner: "bob", project: approvalProject)
        XCTAssertTrue(state.choice(autoApprove: true).autoApprove)
    }

    func testTheApprovalChoiceIsIndependentOfTheRunner() {
        var state = GatewayNewSessionRunnerState(runners: [approvalBob, approvalClaude], defaultRunner: "bob", project: approvalProject)
        state.select(runner: "claude")
        let choice = state.choice(autoApprove: true)
        XCTAssertEqual(choice.runner, "claude")
        XCTAssertTrue(choice.autoApprove, "choosing a runner does not change the approval")
    }

    func testAnOldGatewayWithOneRunnerStillCarriesTheChoice() {
        let state = GatewayNewSessionRunnerState(runners: [approvalBob], defaultRunner: "bob", project: approvalProject)
        XCTAssertFalse(state.offersRunner)
        XCTAssertTrue(state.choice(autoApprove: true).autoApprove)
    }

    func testTheFirstMessageIsNotPartOfTheRequestButTravelsWithTheChoice() {
        var choice = GatewayNewSessionChoice.projectDefault
        choice.firstMessage = "Plan the week"
        XCTAssertEqual(choice.firstMessage, "Plan the week")
        XCTAssertEqual(GatewayNewSessionChoice.projectDefault.firstMessage, "")
    }
}

final class GatewaySessionWithAutoApproveTests: XCTestCase {
    func testTheSettingIsReplacedAndEverythingElseKept() {
        let session = GatewaySession(sessionId: "s", projectId: "p", title: "T", status: .idle, lastActivity: "2026-01-01T00:00:00.000Z",
                                     headSeq: 3, unread: 1, stalled: nil, runner: "bob", autoApprove: false)
        let on = session.withAutoApprove(true)
        XCTAssertTrue(on.autoApprove)
        XCTAssertEqual(on.title, "T")
        XCTAssertEqual(on.runner, "bob")
        XCTAssertEqual(on.headSeq, 3)
        XCTAssertFalse(on.withAutoApprove(false).autoApprove)
    }
}

@MainActor
final class GatewaySessionApprovalOfferTests: XCTestCase {
    private func session(_ id: String, project: String, on: Bool) -> GatewaySession {
        GatewaySession(sessionId: id, projectId: project, title: nil, status: .idle, lastActivity: "2026-01-01T00:00:00.000Z",
                       headSeq: 1, unread: 0, autoApprove: on)
    }

    private let code = GatewayProject(id: "p1", name: "Site", path: "/srv/site")
    private let workspace = GatewayProject(id: "w", name: "Workspace", path: "/srv/w", kind: "productivity")

    func testOnlyAListedSessionOfAnOrdinaryProjectHasAChoice() {
        let sessions = [session("a", project: "p1", on: true), session("b", project: "p1", on: false),
                        session("w1", project: "w", on: false), session("x", project: "gone", on: false)]
        let projects = [code, workspace]
        XCTAssertEqual(GatewayApprovalChoice.offered(sessionId: "a", sessions: sessions, projects: projects), .actWithoutAsking)
        XCTAssertEqual(GatewayApprovalChoice.offered(sessionId: "b", sessions: sessions, projects: projects), .askMe)
        XCTAssertNil(GatewayApprovalChoice.offered(sessionId: "w1", sessions: sessions, projects: projects),
                     "Act without asking never applies in the Productivity workspace")
        XCTAssertNil(GatewayApprovalChoice.offered(sessionId: "x", sessions: sessions, projects: projects),
                     "a session whose project is not known may be a workspace one")
        XCTAssertNil(GatewayApprovalChoice.offered(sessionId: "new", sessions: sessions, projects: projects))
    }
}

final class NewSessionFirstMessageRulesTests: XCTestCase {
    func testTextTurnsCreateIntoStart() {
        XCTAssertNil(NewSessionFirstMessage.toSend("  \n ", preparedProjectId: nil, chosenId: "p1"))
        XCTAssertEqual(NewSessionFirstMessage.toSend("Plan", preparedProjectId: nil, chosenId: "p1"), "Plan")
        XCTAssertEqual(NewSessionFirstMessage.buttonTitle(sending: nil), "Create")
        XCTAssertEqual(NewSessionFirstMessage.buttonTitle(sending: "Plan"), "Start")
    }

    /// An agent's prepared first message takes the box; what was typed for another project is not sent with it.
    func testNothingTypedIsSentWhereAPreparedMessageWaits() {
        XCTAssertNil(NewSessionFirstMessage.toSend("Plan", preparedProjectId: "agents", chosenId: "agents"))
        XCTAssertEqual(NewSessionFirstMessage.toSend("Plan", preparedProjectId: "agents", chosenId: "p1"), "Plan")
    }
}

final class NewSessionOptionsSummaryTests: XCTestCase {
    /// A list that failed to load starts the session with no servers, so the row must not say "Default".
    func testToolsThatDidNotLoadAreSaid() {
        XCTAssertEqual(NewSessionOptionsSummary.line(modelName: nil, modeName: nil, toolsDiffer: false, toolsFailed: true,
                                                     approval: .askMe, separateCopy: false), "No tools (not loaded)")
    }

    /// The separate copy is explained where it cannot be chosen.
    func testAHiddenSeparateCopyIsExplained() {
        let bob = GatewayRunner(id: "bob", name: "Bob")
        let claude = GatewayRunner(id: "claude", name: "Claude")
        let plain = GatewayProject(id: "p1", name: "Site", path: "/srv/site", runner: "bob")
        let copy = GatewayProject(id: "p2", name: "Site copy", path: "/srv/site2", runner: "bob", parentId: "p1")
        var state = GatewayNewSessionRunnerState(runners: [bob, claude], defaultRunner: "bob", project: plain)
        XCTAssertEqual(state.worktreeExplanation, "A separate copy is offered when you pick an agent other than this project's own.")
        state.select(runner: "claude")
        XCTAssertNil(state.worktreeExplanation, "offered, so nothing to explain")
        state.select(project: copy)
        XCTAssertEqual(state.worktreeExplanation, "This project is already a separate copy.")
        let one = GatewayNewSessionRunnerState(runners: [bob], defaultRunner: "bob", project: plain)
        XCTAssertNil(one.worktreeExplanation, "with one agent there was never a choice")
    }

    func testNothingDifferentSaysDefault() {
        XCTAssertEqual(NewSessionOptionsSummary.line(modelName: nil, modeName: nil, toolsDiffer: false, approval: .askMe, separateCopy: false), "Default")
    }

    func testEachThingThatDiffersIsNamed() {
        XCTAssertEqual(NewSessionOptionsSummary.line(modelName: "Haiku", modeName: nil, toolsDiffer: false, approval: .askMe, separateCopy: false), "Haiku")
        XCTAssertEqual(NewSessionOptionsSummary.line(modelName: nil, modeName: "Plan", toolsDiffer: true, approval: .askMe, separateCopy: false), "Plan, Tools changed")
        XCTAssertEqual(NewSessionOptionsSummary.line(modelName: nil, modeName: nil, toolsDiffer: false, approval: .actWithoutAsking, separateCopy: true),
                       "Act without asking, Separate copy")
    }

    func testToolsDifferOnlyWhenTheSetsDiffer() {
        XCTAssertFalse(NewSessionOptionsSummary.toolsDiffer(enabled: ["a", "b"], defaults: ["b", "a"]))
        XCTAssertTrue(NewSessionOptionsSummary.toolsDiffer(enabled: ["a"], defaults: ["a", "b"]))
    }
}

final class GatewayOneAssistantRulesTests: XCTestCase {
    private let assistant = GatewayRunner(id: "assistant", name: "Assistant")
    private let shell = GatewayRunner(id: "assistant-shell", name: "Assistant (shell)", shellOf: "assistant")

    func testARunnerWithShellOfIsNeverOfferedAsAnAgent() {
        let offered = GatewayRunnerRules.choices([assistant, shell, approvalBob])
        XCTAssertEqual(offered.map(\.id), ["assistant", "bob"])
        XCTAssertTrue(GatewayRunnerRules.choices([assistant, shell]).isEmpty, "one agent is no choice")
    }

    func testTheShellVariantReadsAsAssistantWithShell() {
        let runners = [assistant, shell]
        XCTAssertEqual(GatewayRunnerRules.displayName("assistant", runners: runners), "Assistant")
        XCTAssertEqual(GatewayRunnerRules.displayName("assistant-shell", runners: runners), "Assistant, with shell")
        XCTAssertNil(GatewayRunnerRules.displayName("missing", runners: runners))
    }

    func testASessionOnTheShellRunnerShowsItsLabelEvenWithOneAgent() {
        let session = GatewaySession(sessionId: "s", projectId: "p", title: nil, status: .idle, lastActivity: "2026-01-01T00:00:00.000Z",
                                     headSeq: 1, unread: 0, runner: "assistant-shell")
        XCTAssertEqual(GatewaySessionRunnerRules.sessionLabel(session, project: nil, runners: [assistant, shell]), "Assistant, with shell")
    }
}
