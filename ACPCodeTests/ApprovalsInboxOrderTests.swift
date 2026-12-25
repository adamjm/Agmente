import Foundation
import Testing
import ACPClient
@testable import ACPCode

// Plan 27.2, item 7: one approvals list, newest first. A row with no time goes after the dated rows, in the order
// it came. A stored proposal has no time on the phone, so it always follows the dated approvals.

struct ApprovalsInboxOrderTests {
    private func approval(_ id: String, since: String) -> GatewayApproval {
        GatewayApproval(
            approvalId: id, sessionId: "s", projectId: "p",
            toolCall: .object(["title": .string("Run"), "kind": .string("other")]),
            options: [GatewayApprovalOption(optionId: "once", name: "Allow once", kind: "allow_once")],
            since: since
        )
    }

    private func proposal(_ id: String) -> ProdProposal {
        ProdProposal(
            id: id, kind: "task", title: "Title \(id)", summary: "", toolName: "tool", verb: .runTool,
            arguments: [], argsHash: "h", whatRuns: "", expires: Date()
        )
    }

    private func iso(_ date: Date) -> String {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.string(from: date)
    }

    @Test func newestApprovalFirstThenProposals() {
        let base = Date(timeIntervalSince1970: 1_800_000_000)
        let older = approval("a", since: iso(base))
        let newer = approval("b", since: iso(base.addingTimeInterval(7200)))
        let rows = ApprovalInboxOrder.newestFirst([.proposal(proposal("p")), .approval(older), .approval(newer)])
        #expect(rows.map(\.id) == ["approval-b", "approval-a", "proposal-p"])
    }

    @Test func undatedApprovalGoesAfterDatedOnesAndKeepsItsPlace() {
        let base = Date(timeIntervalSince1970: 1_800_000_000)
        let undatedFirst = approval("u1", since: "")
        let dated = approval("d", since: iso(base))
        let undatedSecond = approval("u2", since: "")
        let rows = ApprovalInboxOrder.newestFirst([.approval(undatedFirst), .approval(dated), .approval(undatedSecond)])
        #expect(rows.map(\.id) == ["approval-d", "approval-u1", "approval-u2"])
    }

    @Test func proposalsKeepTheirOrder() {
        let rows = ApprovalInboxOrder.newestFirst([.proposal(proposal("first")), .proposal(proposal("second"))])
        #expect(rows.map(\.id) == ["proposal-first", "proposal-second"])
    }
}
