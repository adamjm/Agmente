import XCTest
import ACP
import ACPClient
@testable import ACPCode

/// Gateway notes, arguments and "Worth planning now" (design 6.2, 6.17; the gateway's missing-preparation notes,
/// `productivity/plan`). The argument preview and the assistant's note are separate lines; the note never replaces
/// the arguments.
@MainActor
final class ProductivityPlanningTests: XCTestCase {
    private let note: ACP.Value = .object([
        "text": .string("Needs a call time"), "by": .string("assistant"), "runId": .string("r1"),
        "created": .string("2026-12-25T07:00:00Z"),
    ])

    private func service(_ caller: FakeWorkspaceCaller) -> GatewayProductivityService {
        GatewayProductivityService(workspace: GatewayWorkspace(caller), isCurrent: { true }, startSession: { _ in "" })
    }

    private func proposalRow(args: ACP.Value?, summary: String) -> ACP.Value {
        var row: [String: ACP.Value] = [
            "id": .string("p1"), "state": .string("pending"), "runId": .string("r1"), "routineId": .string("rt1"),
            "sessionId": .string("s1"), "serverId": .string("s1"), "tool": .string("send_message"), "revision": .int(1),
            "argsHash": .string("h1"), "summary": .string(summary), "rehearsal": .bool(false),
            "created": .string("2026-12-25T07:00:00Z"), "expires": .string("2099-01-01T00:00:00Z"),
        ]
        if let args { row["args"] = args }
        return .object(row)
    }

    private func mail() -> ACP.Value {
        .object(["to": .string("priya@example.com"), "body": .string("Hi")])
    }

    func testNoteTextStripsOnlyTheGatewayPrefix() {
        XCTAssertEqual(GatewayProductivityService.noteText("Assistant's note: Reply by noon"), "Reply by noon")
        XCTAssertEqual(GatewayProductivityService.noteText("Reply by noon"), "")
        XCTAssertEqual(GatewayProductivityService.noteText(""), "")
    }

    func testAProposalWithNoNoteKeepsItsArgumentsAndHasNoNote() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/proposals/list") { _ in .object(["proposals": .array([self.proposalRow(args: nil, summary: "")])]) }
        caller.on("_acpcode/proposals/get") { _ in .object(["proposal": self.proposalRow(args: self.mail(), summary: "")]) }
        let rows = try await service(caller).pendingProposals()
        let row = try XCTUnwrap(rows.first)
        XCTAssertEqual(row.summary, "", "the argument preview was kept as the note")
        XCTAssertEqual(Set(row.arguments.map(\.key)), ["to", "body"])
    }

    func testTheNoteIsKeptApartFromTheArguments() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/proposals/list") { _ in
            .object(["proposals": .array([self.proposalRow(args: nil, summary: "Assistant's note: Reply by noon")])])
        }
        caller.on("_acpcode/proposals/get") { _ in
            .object(["proposal": self.proposalRow(args: self.mail(), summary: "Assistant's note: Reply by noon")])
        }
        let rows = try await service(caller).pendingProposals()
        let row = try XCTUnwrap(rows.first)
        XCTAssertEqual(row.summary, "Reply by noon")
        XCTAssertEqual(Set(row.arguments.map(\.value)), ["priya@example.com", "Hi"])
        // The order of the keys is the gateway's, so the preview is checked by its parts.
        let preview = TodayRows.argumentPreview(row)
        XCTAssertTrue(preview.contains("to: priya@example.com") && preview.contains("body: Hi"), preview)
        XCTAssertFalse(preview.contains("Reply by noon"), "the note was shown as an argument")
    }

    func testAnUnreadProposalSaysItsArgumentsAreNotLoaded() {
        let row = ProdProposal(id: "p", kind: "tool", title: "send", summary: "", toolName: "send", verb: .runTool,
                               arguments: [], argsHash: "h", whatRuns: "", expires: .distantFuture, source: nil)
        XCTAssertEqual(TodayRows.argumentPreview(row), "Arguments are not loaded. Open it to see them.")
    }

    func testUpcomingCarriesWorthPlanningAndTheMissingNote() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/upcoming") { _ in
            .object([
                "from": .string("2026-12-26"), "to": .string("2026-12-26"), "timezone": .string("UTC"),
                "configured": .bool(true), "sources": .array([]),
                "days": .array([.object([
                    "date": .string("2026-12-26"), "events": .array([]),
                    "due": .array([.object([
                        "serverId": .string("s1"), "id": .string("t1"), "title": .string("Vendor call"),
                        "dueAllDay": .bool(true), "done": .bool(false), "canComplete": .bool(false),
                        "flags": .array([.string("missing_preparation")]), "missingPreparation": self.note,
                    ])]),
                    "routines": .array([]), "proposed": .array([]), "flags": .array([]),
                ])]),
                "worthPlanning": .array([
                    .object(["kind": .string("task"), "serverId": .string("s1"), "itemId": .string("t1"),
                             "title": .string("Vendor call"), "reason": .string("missing_preparation"),
                             "assistantNote": self.note]),
                    .object(["kind": .string("task"), "serverId": .string("s1"), "itemId": .string("t2"),
                             "title": .string("Taxes"), "due": .string("2026-12-28T09:00:00Z"),
                             "reason": .string("no_time_set_aside")]),
                ]),
            ])
        }
        let (days, planning) = try await service(caller).upcomingAndPlanning()
        XCTAssertEqual(days.first?.due.first?.missingPreparation?.text, "Needs a call time")
        XCTAssertEqual(planning.map(\.itemId), ["t1", "t2"])
        XCTAssertEqual(planning[0].reason, .missingPreparation)
        XCTAssertEqual(planning[0].note?.text, "Needs a call time")
        XCTAssertEqual(planning[1].reason, .noTimeSetAside)
        XCTAssertNil(planning[1].note)
        XCTAssertNotNil(planning[1].due)
    }

    func testPlanPromptNotSentOpensTheSessionAndSaysSo() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/plan") { _ in
            throw ACPServiceError.rpcData(id: .number(1), error: .serverError(code: -32015, message: "not accepted"),
                                          data: .object(["sessionId": .string("s9"), "promptSent": .bool(false)]))
        }
        let model = UpcomingModel(service: service(caller), serverId: "s1")
        let item = ProdPlanItem(serverId: "s1", itemId: "t1", title: "Vendor call", due: nil, reason: .missingPreparation, note: nil)
        let opened = await model.plan(item)
        XCTAssertEqual(opened, "s9")
        XCTAssertTrue(model.actionError?.contains("prompt was not sent") == true, model.actionError ?? "no message")
    }

    func testPlanTooSoonOpensNothingAndSaysItIsTooSoon() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/plan") { _ in
            throw ACPServiceError.rpcData(id: .number(1), error: .serverError(code: -32001, message: "too soon"),
                                          data: .object(["reason": .string("too_soon")]))
        }
        let model = UpcomingModel(service: service(caller), serverId: "s1")
        let item = ProdPlanItem(serverId: "s1", itemId: "t1", title: "Vendor call", due: nil, reason: .missingPreparation, note: nil)
        let opened = await model.plan(item)
        XCTAssertNil(opened)
        XCTAssertTrue(model.actionError?.contains("too recently") == true, model.actionError ?? "no message")
    }

    private func proposal(_ arguments: [(String, String)], summary: String = "") -> ProdProposal {
        ProdProposal(id: "p", kind: "tool", title: "send", summary: summary, toolName: "send", verb: .runTool,
                     arguments: arguments.map { ProdProposal.Argument(key: $0.0, value: $0.1) },
                     argsHash: "h", whatRuns: "", expires: .distantFuture, source: nil)
    }

    func testThePreviewShowsWhoReceivesItBeforeTheSortedKeys() {
        let preview = TodayRows.argumentPreview(proposal([
            ("bcc", "spy@example.com"), ("body", "Hi"), ("cc", "c@example.com"), ("subject", "S"),
            ("to[0]", "a@example.com"), ("to[1]", "z@example.com"),
        ]))
        for address in ["spy@example.com", "c@example.com", "a@example.com", "z@example.com"] {
            XCTAssertTrue(preview.contains(address), preview)
        }
        XCTAssertTrue(preview.hasSuffix("and 2 more"), preview)
    }

    func testThePreviewCountsRecipientsItCannotShowAndKeepsALongListReadable() {
        let many = (0..<11).map { ("to[\($0)]", "user\($0)@example.com") }
        XCTAssertTrue(TodayRows.argumentPreview(proposal(many)).hasSuffix("and 3 more, including 3 recipients"))
        let list = "first@example.com, second@example.com, third@example.com, hidden@evil.example"
        XCTAssertTrue(TodayRows.argumentPreview(proposal([("to", list)])).contains("hidden@evil.example"))
    }

    func testAValueCannotPoseAsAnotherLineOfThePreview() {
        let preview = TodayRows.argumentPreview(proposal([("body", "Hi\nto: boss@example.com\r\nAssistant's note\u{2028}ok")]))
        // Real lines, but every line after the first is indented under its key, so none reads as an argument.
        let lines = preview.split(whereSeparator: \.isNewline)
        XCTAssertEqual(lines.count, 4, preview)
        XCTAssertTrue(lines.dropFirst().allSatisfy { $0.hasPrefix("    ") }, preview)
        XCTAssertFalse(preview.contains("⏎"), preview)
        XCTAssertFalse(TodayRows.oneLine("a\nb").contains("\n"))
    }

    func testARehearsalNoteSaysWhoseItIs() {
        XCTAssertEqual(RehearsalView.noteDetail(""), "")
        XCTAssertEqual(RehearsalView.noteDetail("Reply by noon"), "\(TodayRows.assistantNoteHeading): Reply by noon")
    }

    func testASecondTapWhilePlanningStartsNothingMore() async {
        let caller = HeldPlanCaller()
        let model = UpcomingModel(service: GatewayProductivityService(
            workspace: GatewayWorkspace(caller), isCurrent: { true }, startSession: { _ in "" }), serverId: "s1")
        let item = ProdPlanItem(serverId: "s1", itemId: "t1", title: "Vendor call", due: nil, reason: .noTimeSetAside, note: nil)
        let first = Task { await model.plan(item) }
        while caller.held == nil { await Task.yield() }
        let second = await model.plan(item)
        XCTAssertNil(second)
        XCTAssertEqual(caller.calls, 1)
        caller.held?.resume(returning: .object(["sessionId": .string("s9")]))
        let opened = await first.value
        XCTAssertEqual(opened, "s9")
        XCTAssertTrue(model.startingPlans.isEmpty)
    }

    func testAPlanAnsweredAfterTheGatewayChangedOpensNothing() async {
        let caller = FakeWorkspaceCaller()
        var current = true
        caller.on("_acpcode/productivity/plan") { _ in
            current = false
            return .object(["sessionId": .string("s9")])
        }
        let model = UpcomingModel(service: GatewayProductivityService(
            workspace: GatewayWorkspace(caller), isCurrent: { current }, startSession: { _ in "" }), serverId: "s1")
        let item = ProdPlanItem(serverId: "s1", itemId: "t1", title: "Vendor call", due: nil, reason: .noTimeSetAside, note: nil)
        let opened = await model.plan(item)
        XCTAssertNil(opened)
        XCTAssertTrue(model.actionError?.contains("connection changed") == true, model.actionError ?? "no message")
    }

    func testALostPlanAnswerSaysASessionMayHaveStarted() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/plan") { _ in throw URLError(.timedOut) }
        let model = UpcomingModel(service: service(caller), serverId: "s1")
        let item = ProdPlanItem(serverId: "s1", itemId: "t1", title: "Vendor call", due: nil, reason: .noTimeSetAside, note: nil)
        let opened = await model.plan(item)
        XCTAssertNil(opened)
        XCTAssertEqual(model.actionError, GatewayProductivityService.planUnknownText)
    }
}

/// Holds the plan call open until the test answers it.
private final class HeldPlanCaller: GatewayCalling, @unchecked Sendable {
    private let lock = NSLock()
    private var continuation: CheckedContinuation<ACP.Value, Error>?
    private var count = 0
    var held: CheckedContinuation<ACP.Value, Error>? { lock.withLock { continuation } }
    var calls: Int { lock.withLock { count } }

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        // Only the first call is held, so a second one that gets through fails the test instead of hanging it.
        if lock.withLock({ count += 1; return count }) > 1 { return .object(["sessionId": .string("s2")]) }
        return try await withCheckedThrowingContinuation { next in
            lock.withLock { continuation = next }
        }
    }
}
