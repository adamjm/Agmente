import XCTest
import ACP
@testable import ACPCode
import ACPClient

/// FR-56: a productivity tool approval shows every argument before its Allow button can be tapped.
@MainActor
final class ProductivityToolApprovalTests: XCTestCase {

    private func decodeValue(_ json: String) throws -> ACP.Value {
        try JSONDecoder().decode(ACP.Value.self, from: Data(json.utf8))
    }

    private func toolCall(meta: String?, rawInput: String) throws -> ACP.Value {
        let metaPart = meta.map { ", \"_meta\": {\"acpcode/tool\": \($0)}" } ?? ""
        return try decodeValue("{\"toolCallId\": \"t1\", \"title\": \"mail: send_reply\", \"kind\": \"other\", \"rawInput\": \(rawInput)\(metaPart)}")
    }

    // MARK: Recognising productivity approvals

    func testOrdinaryToolCallIsNotAProductivityApproval() throws {
        let call = try decodeValue("{\"toolCallId\": \"t1\", \"title\": \"Run ls\", \"kind\": \"execute\", \"rawInput\": {\"command\": \"ls\"}}")
        XCTAssertNil(ProductivityToolApproval.from(toolCall: call))
    }

    func testMetaWithoutObjectIsNotAProductivityApproval() throws {
        let call = try toolCall(meta: "\"oops\"", rawInput: "{}")
        XCTAssertNil(ProductivityToolApproval.from(toolCall: call))
    }

    func testReadsServerToolAndRepeatCount() throws {
        let call = try toolCall(meta: "{\"server\": \"mail\", \"tool\": \"send_reply\", \"repeat\": 2}", rawInput: "{\"to\": \"a@example.com\"}")
        let approval = try XCTUnwrap(ProductivityToolApproval.from(toolCall: call))
        XCTAssertEqual(approval.server, "mail")
        XCTAssertEqual(approval.tool, "send_reply")
        XCTAssertEqual(approval.repeatCount, 2)
    }

    func testRepeatNoticeOnlyWhenRepeated() throws {
        let first = try XCTUnwrap(ProductivityToolApproval.from(
            toolCall: try toolCall(meta: "{\"server\": \"s\", \"tool\": \"t\", \"repeat\": 0}", rawInput: "{}")))
        XCTAssertNil(first.repeatNotice)

        let again = try XCTUnwrap(ProductivityToolApproval.from(
            toolCall: try toolCall(meta: "{\"server\": \"s\", \"tool\": \"t\", \"repeat\": 1}", rawInput: "{}")))
        XCTAssertEqual(again.repeatNotice, "The assistant already asked for exactly this once.")
    }

    // MARK: Every argument, nested values included

    func testFlattensNestedObjectsAndListsWithAPathPerValue() throws {
        let call = try toolCall(
            meta: "{\"server\": \"cal\", \"tool\": \"move_event\", \"repeat\": 0}",
            rawInput: """
            {"event": {"id": "e1", "when": {"start": "09:00", "end": "10:00"}}, "attendees": ["a@example.com", {"email": "b@example.com"}], "notify": true, "note": null, "tags": [], "meta": {}}
            """
        )
        let approval = try XCTUnwrap(ProductivityToolApproval.from(toolCall: call))
        let rows = Dictionary(uniqueKeysWithValues: approval.arguments.map { ($0.key, $0.value) })

        XCTAssertEqual(rows["event.id"], "e1")
        XCTAssertEqual(rows["event.when.start"], "09:00")
        XCTAssertEqual(rows["event.when.end"], "10:00")
        XCTAssertEqual(rows["attendees[0]"], "a@example.com")
        XCTAssertEqual(rows["attendees[1].email"], "b@example.com")
        XCTAssertEqual(rows["notify"], "true")
        XCTAssertEqual(rows["note"], "null")
        XCTAssertEqual(rows["tags"], "[]")
        XCTAssertEqual(rows["meta"], "{}")
        XCTAssertEqual(approval.arguments.count, 9, "no argument is left out")
    }

    func testLongTextIsNotCut() throws {
        let long = String(repeating: "abcdefghij", count: 600) // 6,000 characters
        let call = try toolCall(meta: "{\"server\": \"s\", \"tool\": \"t\", \"repeat\": 0}", rawInput: "{\"body\": \"\(long)\"}")
        let approval = try XCTUnwrap(ProductivityToolApproval.from(toolCall: call))
        XCTAssertEqual(approval.arguments.first { $0.key == "body" }?.value, long)
    }

    func testEmptyTextIsShownAsEmpty() throws {
        let call = try toolCall(meta: "{\"server\": \"s\", \"tool\": \"t\", \"repeat\": 0}", rawInput: "{\"subject\": \"\"}")
        let approval = try XCTUnwrap(ProductivityToolApproval.from(toolCall: call))
        XCTAssertEqual(approval.arguments.first?.value, "(empty)")
    }

    func testNoArgumentsGivesNoRows() throws {
        let call = try toolCall(meta: "{\"server\": \"s\", \"tool\": \"t\", \"repeat\": 0}", rawInput: "{}")
        let approval = try XCTUnwrap(ProductivityToolApproval.from(toolCall: call))
        XCTAssertTrue(approval.arguments.isEmpty)
    }

    func testHiddenCharactersAreRevealedAsMarkers() throws {
        let call = try toolCall(meta: "{\"server\": \"s\", \"tool\": \"t\", \"repeat\": 0}", rawInput: "{\"to\": \"pay\\u202Ement@example.com\"}")
        let approval = try XCTUnwrap(ProductivityToolApproval.from(toolCall: call))
        let row = try XCTUnwrap(approval.arguments.first)
        XCTAssertTrue(ProposalReviewModel.visible(row.value).contains("⟨U+202E⟩"))
    }

    // MARK: Numbers

    func testIntegersBeyondDoublePrecisionStayExact() throws {
        let call = try toolCall(meta: "{\"server\": \"s\", \"tool\": \"t\", \"repeat\": 0}", rawInput: "{\"count\": 9007199254740993}")
        let approval = try XCTUnwrap(ProductivityToolApproval.from(toolCall: call))
        XCTAssertEqual(approval.arguments.first?.value, "9007199254740993")
    }

    func testDecimalsKeepTheirValue() throws {
        let call = try toolCall(meta: "{\"server\": \"s\", \"tool\": \"t\", \"repeat\": 0}", rawInput: "{\"amount\": 0.1}")
        let approval = try XCTUnwrap(ProductivityToolApproval.from(toolCall: call))
        XCTAssertEqual(approval.arguments.first?.value, "0.1")
    }

    // MARK: The gate on Allow

    func testAllowIsHeldUntilArgumentsAreShown() {
        var gate = ProductivityApprovalGate(reviewRequired: true, argumentsShown: false)
        XCTAssertFalse(gate.isEnabled(allowOption: true))
        XCTAssertTrue(gate.isEnabled(allowOption: false), "reject is never held")

        gate.argumentsAppeared()
        XCTAssertTrue(gate.isEnabled(allowOption: true))
    }

    func testOrdinaryApprovalIsNeverHeld() {
        let gate = ProductivityApprovalGate(reviewRequired: false, argumentsShown: false)
        XCTAssertTrue(gate.isEnabled(allowOption: true))
        XCTAssertTrue(gate.isEnabled(allowOption: false))
    }

    // MARK: Inbox approvals decode the same way

    func testInboxApprovalCarriesTheDetail() throws {
        let json = """
        {"approvalId": "acpcode-perm-1", "sessionId": "s1", "projectId": "p1",
         "toolCall": {"toolCallId": "t1", "title": "mail: send_reply", "kind": "other",
                      "rawInput": {"to": "a@example.com", "body": "Hi"},
                      "_meta": {"acpcode/tool": {"server": "mail", "tool": "send_reply", "repeat": 0}}},
         "options": [{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
                     {"optionId": "reject_once", "name": "Reject", "kind": "reject_once"}],
         "since": "2026-12-23T09:00:00.000Z"}
        """
        let approval = try JSONDecoder().decode(GatewayApproval.self, from: Data(json.utf8))
        let detail = try XCTUnwrap(ProductivityToolApproval.from(toolCall: approval.toolCall))
        XCTAssertEqual(detail.arguments.map(\.key), ["body", "to"])
    }

    // MARK: Failing closed

    private let plainCall = "{\"toolCallId\": \"t1\", \"title\": \"Run\", \"rawInput\": {\"command\": \"ls\"}}"

    func testMalformedMetaIsReviewedAndBlocked() throws {
        for meta in ["\"oops\"", "null", "{}", "{\"server\": 1, \"tool\": \"t\"}"] {
            let call = try toolCall(meta: meta, rawInput: "{\"to\": \"a\"}")
            let approval = try XCTUnwrap(ProductivityToolApproval.review(toolCall: call, projectKind: .ordinary), meta)
            XCTAssertNotNil(approval.blockReason, meta)
            XCTAssertEqual(approval.arguments.map(\.key), ["to"])
            XCTAssertEqual(approval.heading, "mail: send_reply", "the title stands in for the names")
        }
    }

    func testWorkspaceApprovalWithoutMetaIsReviewed() throws {
        let call = try decodeValue(plainCall)
        XCTAssertNil(ProductivityToolApproval.review(toolCall: call, projectKind: .ordinary))
        let approval = try XCTUnwrap(ProductivityToolApproval.review(toolCall: call, projectKind: .workspace))
        XCTAssertNil(approval.blockReason)
        XCTAssertEqual(approval.arguments.map(\.value), ["ls"])
        XCTAssertNotNil(ProductivityToolApproval.review(toolCall: call, projectKind: .unknown))

        let bare = try decodeValue("{\"toolCallId\": \"t1\", \"title\": \"mail: send\"}")
        XCTAssertNotNil(ProductivityToolApproval.review(toolCall: bare, projectKind: .workspace)?.blockReason)
        XCTAssertNotNil(ProductivityToolApproval.review(toolCall: nil, projectKind: .workspace)?.blockReason)
    }

    func testProjectKindLookup() throws {
        func project(_ id: String, _ kind: String?) throws -> GatewayProject {
            let kindPart = kind.map { ",\"kind\":\"\($0)\"" } ?? ""
            let json = "{\"id\":\"\(id)\",\"name\":\"n\",\"path\":\"/p\"\(kindPart)}"
            return try JSONDecoder().decode(GatewayProject.self, from: Data(json.utf8))
        }
        let code = try project("a", nil), workspace = try project("w", "productivity")
        XCTAssertEqual(ApprovalProjectKind.of(projectId: "a", in: [code, workspace]), .ordinary)
        XCTAssertEqual(ApprovalProjectKind.of(projectId: "w", in: [code, workspace]), .workspace)
        XCTAssertEqual(ApprovalProjectKind.of(projectId: nil, in: [code, workspace]), .unknown)
        XCTAssertEqual(ApprovalProjectKind.of(projectId: "x", in: []), .unknown)
        XCTAssertEqual(ApprovalProjectKind.of(projectId: nil, in: [code]), .ordinary)
    }

    // MARK: What cannot be shown cannot be allowed

    private func approval(_ rawInput: String) throws -> ProductivityToolApproval {
        try XCTUnwrap(ProductivityToolApproval.from(
            toolCall: try toolCall(meta: "{\"server\": \"s\", \"tool\": \"t\"}", rawInput: rawInput)))
    }

    func testNumbersThatLostDigitsBlockAllow() throws {
        for number in ["18446744073709551615", "-9223372036854775809", "9223372036854775808"] {
            XCTAssertNotNil(try approval("{\"a\": [{\"amount\": \(number)}]}").blockReason, number)
        }
        for number in ["9223372036854775807", "0.1", "-5"] {
            let shown = try approval("{\"amount\": \(number)}")
            XCTAssertNil(shown.blockReason, number)
            XCTAssertTrue(shown.hasNumbers, "the person is told numbers may be rounded here")
        }
        XCTAssertFalse(try approval("{\"a\": \"1\"}").hasNumbers)
    }

    func testTooManyOrTooLongArgumentsBlockAllowAndStayBounded() throws {
        let many = (0..<5_000).map { "\"k\($0)\": \"v\"" }.joined(separator: ",")
        let wide = try approval("{\(many)}")
        XCTAssertNotNil(wide.blockReason)
        XCTAssertLessThanOrEqual(wide.displayPieces.count, ProductivityToolApproval.maxRows)

        let long = try approval("{\"body\": \"\(String(repeating: "a", count: 300_000))\"}")
        XCTAssertNotNil(long.blockReason)
        XCTAssertLessThanOrEqual(long.displayPieces.reduce(0) { $0 + $1.text.count }, ProductivityToolApproval.maxCharacters)

        let fits = String(repeating: "abcdefghij", count: 600)
        let shown = try approval("{\"body\": \"\(fits)\"}")
        XCTAssertNil(shown.blockReason)
        XCTAssertEqual(shown.displayPieces.map(\.text).joined(), fits, "split, never cut")
    }

    func testBlockedApprovalNeverAllowsButStillRejects() {
        var gate = ProductivityApprovalGate(reviewRequired: true, blocked: true)
        gate.argumentsAppeared()
        XCTAssertFalse(gate.isEnabled(allowOption: true))
        XCTAssertTrue(gate.isEnabled(allowOption: false))
    }

    // MARK: Text that could mislead

    func testKeysAndTextThatReadAsSomethingElseAreQuoted() throws {
        let rows = try approval("{\"a.b\": \"x\", \"a\": {\"b\": \"null\"}, \"\": \" pad \", \"n\": \"5\"}").arguments
        XCTAssertEqual(Set(rows.map(\.key)).count, 4)
        let values = Dictionary(uniqueKeysWithValues: rows.map { ($0.key, $0.value) })
        XCTAssertEqual(values["[\"a.b\"]"], "x")
        XCTAssertEqual(values["a.b"], "\"null\" (text)")
        XCTAssertEqual(values["[\"\"]"], "\" pad \" (text)")
        XCTAssertEqual(values["n"], "\"5\" (text)")
    }

    func testHiddenCharactersInKeysAndNamesAreMarked() throws {
        let shown = try approval("{\"t\\u200Bo\": \"x\"}")
        XCTAssertEqual(shown.displayPieces.first?.key, "t⟨U+200B⟩o")
        let spoofed = try XCTUnwrap(ProductivityToolApproval.from(
            toolCall: try toolCall(meta: "{\"server\": \"m\\u202Eail\", \"tool\": \"t\"}", rawInput: "{}")))
        XCTAssertEqual(spoofed.heading, "m⟨U+202E⟩ail: t")
        XCTAssertNotNil(spoofed.lookAlikeWarning)
    }

    // MARK: Every way a request reaches the chat

    func testSessionRequestCarriesTheReviewToTheRowAndTheStrip() throws {
        let viewModel = ACPSessionViewModel(dependencies: .init(getService: { nil }, append: { _ in }, logWire: { _, _ in }))
        let params = try decodeValue("""
        {"sessionId": "s1", "toolCall": \(plainCall),
         "options": [{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"}]}
        """)
        viewModel.handlePermissionRequest(ACP.AnyRequest(id: .string("acpcode-perm-1"), method: "session/request_permission", params: params),
                                          projectKind: .workspace)
        let tool = try XCTUnwrap(viewModel.chatMessages.last?.segments.last?.toolCall)
        XCTAssertNotNil(tool.productivityApproval)
        XCTAssertEqual(RunningWorkEvents.openApprovals(in: viewModel.chatMessages).first?.productivity, tool.productivityApproval)
    }
}
