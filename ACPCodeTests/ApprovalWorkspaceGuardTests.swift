import XCTest
import ACP
@testable import ACPCode
import ACPClient
import ACPCodeLiveApproval

/// Task 12.8, D-142: an approval of the productivity workspace has no answer control outside the app's own
/// screens. Rules: the Live Activity shows no Once or Deny; the Live Activity intents and any other answer
/// path refuse it; an approval whose project is unknown, or whose project list has not loaded, is refused.
final class ApprovalWorkspaceGuardTests: XCTestCase {
    private let serverId = UUID(uuidString: "6F1C2B7E-1111-4222-8333-444455556666")!
    private let now = Date(timeIntervalSince1970: 1_800_000_000)

    private func iso(_ date: Date) -> String {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.string(from: date)
    }

    private func approval(projectId: String) -> GatewayApproval {
        GatewayApproval(
            approvalId: "acpcode-perm-1",
            sessionId: "sess-1",
            projectId: projectId,
            toolCall: .object(["title": .string("Send mail"), "kind": .string("other")]),
            options: [
                GatewayApprovalOption(optionId: "once", name: "Allow once", kind: "allow_once"),
                GatewayApprovalOption(optionId: "no", name: "Reject", kind: "reject_once"),
            ],
            since: iso(now.addingTimeInterval(-30))
        )
    }

    private func project(_ id: String, kind: String?) -> GatewayProject {
        GatewayProject(id: id, name: "P", path: "/srv/\(id)", kind: kind)
    }

    // MARK: - The rule

    func testNotLoadedProjectListRefusesAnswerControls() {
        XCTAssertFalse(ApprovalAnswerability.allowsAnswerControls(projectId: "p1", projects: nil))
    }

    func testUnknownProjectRefusesAnswerControls() {
        XCTAssertFalse(ApprovalAnswerability.allowsAnswerControls(projectId: "missing", projects: [project("p1", kind: nil)]))
    }

    func testWorkspaceProjectRefusesAnswerControls() {
        XCTAssertFalse(ApprovalAnswerability.allowsAnswerControls(projectId: "w", projects: [project("w", kind: "productivity")]))
    }

    func testUnknownFutureKindRefusesAnswerControls() {
        XCTAssertFalse(ApprovalAnswerability.allowsAnswerControls(projectId: "x", projects: [project("x", kind: "new-kind")]))
    }

    func testOrdinaryProjectAllowsAnswerControls() {
        XCTAssertTrue(ApprovalAnswerability.allowsAnswerControls(projectId: "p1", projects: [project("p1", kind: nil)]))
    }

    func testCodeKindAllowsAnswerControls() {
        XCTAssertTrue(ApprovalAnswerability.allowsAnswerControls(projectId: "p1", projects: [project("p1", kind: "code")]))
    }

    // MARK: - Live Activity content

    private func content(_ approvals: [GatewayApproval], allows: (String) -> Bool) -> ApprovalActivityStateMapper.Content? {
        ApprovalActivityStateMapper.content(
            for: approvals,
            serverId: serverId,
            now: now,
            projectName: { _ in "Work" },
            allowsAnswer: allows
        )
    }

    func testAWorkspaceApprovalShowsNoOnceOrDenyButKeepsTheCountAndOpenLink() throws {
        let result = try XCTUnwrap(content([approval(projectId: "w")]) { _ in false })
        XCTAssertNil(result.state.allowOnceOptionId)
        XCTAssertNil(result.state.denyOptionId)
        XCTAssertEqual(result.state.pendingCount, 1)
        XCTAssertNotNil(result.state.openLink, "the Open link only navigates, so it stays")
    }

    func testAnOrdinaryApprovalKeepsOnceAndDeny() throws {
        let result = try XCTUnwrap(content([approval(projectId: "p1")]) { _ in true })
        XCTAssertEqual(result.state.allowOnceOptionId, "once")
        XCTAssertEqual(result.state.denyOptionId, "no")
    }

    // MARK: - Answer path

    private final class FakeCaller: GatewayCalling, @unchecked Sendable {
        var pending: [GatewayApproval] = []
        var answered: [String] = []
        var projects: [GatewayProject] = []
        var projectCalls = 0

        func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
            switch method {
            case "_acpcode/approvals/pending":
                let list = try JSONDecoder().decode(ACP.Value.self, from: JSONEncoder().encode(pending))
                return .object(["approvals": list])
            case "_acpcode/projects/list":
                projectCalls += 1
                let list = try JSONDecoder().decode(ACP.Value.self, from: JSONEncoder().encode(projects))
                return .object(["projects": list])
            case "_acpcode/approvals/answer":
                answered.append(params?["approvalId"]?.stringValue ?? "")
                return .object([:])
            default:
                return .null
            }
        }
    }

    @MainActor
    func testTheIntentAnswerPathRefusesAWorkspaceApprovalAndSendsNothing() async {
        let caller = FakeCaller()
        caller.pending = [approval(projectId: "w")]
        let service = ApprovalAnswerService()
        service.clientProvider = { GatewayClient(caller) }
        service.answerAllowed = { _ in false }
        let outcome = await service.answer(approvalId: "acpcode-perm-1", optionId: "once", role: .once)
        XCTAssertEqual(outcome, .notSent("This approval is answered in ACP Code."))
        XCTAssertEqual(caller.answered, [], "no answer reaches the gateway")
    }

    @MainActor
    func testTheIntentAnswerPathWithNoAnswerRuleRefusesEverything() async {
        let caller = FakeCaller()
        caller.pending = [approval(projectId: "p1")]
        let service = ApprovalAnswerService()
        service.clientProvider = { GatewayClient(caller) }
        let outcome = await service.answer(approvalId: "acpcode-perm-1", optionId: "once", role: .once)
        XCTAssertEqual(caller.answered, [], "without a rule the service fails closed")
        XCTAssertNotEqual(outcome, .answered)
    }

    @MainActor
    func testTheIntentAnswerPathStillAnswersAnOrdinaryApproval() async {
        let caller = FakeCaller()
        caller.pending = [approval(projectId: "p1")]
        let service = ApprovalAnswerService()
        service.clientProvider = { GatewayClient(caller) }
        service.answerAllowed = { _ in true }
        let outcome = await service.answer(approvalId: "acpcode-perm-1", optionId: "once", role: .once)
        XCTAssertEqual(outcome, .answered)
        XCTAssertEqual(caller.answered, ["acpcode-perm-1"])
    }

    // MARK: - The project list behind the rule

    private final class Selection {
        var serverId: UUID? = UUID()
        var home: [GatewayProject]?
    }

    @MainActor
    private func projects(_ selection: Selection, _ caller: FakeCaller) -> ApprovalProjects {
        ApprovalProjects(serverId: { selection.serverId }, home: { selection.home }, client: { GatewayClient(caller) })
    }

    @MainActor
    func testAnUnloadedHomeListIsAskedOfTheGateway() async {
        let caller = FakeCaller()
        caller.projects = [project("p1", kind: nil), project("w", kind: "productivity")]
        let known = projects(Selection(), caller)
        XCTAssertFalse(known.allows("p1"))
        let ordinary = await known.allowsLoading("p1")
        XCTAssertTrue(ordinary, "an ordinary approval keeps its answer before any screen has loaded the list")
        let workspace = await known.allowsLoading("w")
        XCTAssertFalse(workspace)
    }

    @MainActor
    func testAProjectTheGatewayDoesNotListIsAskedOnceAndRefused() async {
        let caller = FakeCaller()
        let known = projects(Selection(), caller)
        _ = await known.loadIfNeeded("")
        _ = await known.loadIfNeeded("")
        XCTAssertEqual(caller.projectCalls, 1)
        XCTAssertFalse(known.allows(""))
    }

    @MainActor
    func testAFetchedListIsNotUsedForAnotherServer() async {
        let caller = FakeCaller()
        caller.projects = [project("p1", kind: nil)]
        let selection = Selection()
        let known = projects(selection, caller)
        _ = await known.loadIfNeeded("p1")
        XCTAssertTrue(known.allows("p1"))
        selection.serverId = UUID()
        XCTAssertFalse(known.allows("p1"))
    }
}
