import XCTest
import ACP
@testable import ACPClient

/// Records each call and answers from a table, or throws the error it was given.
private final class WorkspaceFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]
    var error: Error?

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        if let error { throw error }
        return results[method] ?? .null
    }
}

private func refusal(_ code: Int, _ message: String, reason: String? = nil, extra: [String: ACP.Value] = [:]) -> ACPServiceError {
    var data: [String: ACP.Value] = extra
    if let reason { data["reason"] = .string(reason) }
    let error = ACPError.serverError(code: code, message: message)
    return ACPServiceError.rpcData(id: .number(1), error: error, data: .object(data))
}

final class GatewayWorkspaceTests: XCTestCase {
    private let stamp = "2026-12-23T09:00:00.000Z"

    // MARK: - productivity/info

    func testInfoDecodesWorkspaceRunnersAndCounts() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/productivity/info"] = .object([
            "workspace": .object(["projectId": .string("ws1"), "path": .string("/Users/me/Workspace")]),
            "runner": .string("assistant"),
            "shellRunner": .string("assistant-shell"),
            "timezone": .string("Europe/London"),
            "workingHours": .array([.string("09:00"), .string("18:00")]),
            "counts": .object(["approvals": .int(2), "openTasks": .int(0), "failedRoutines": .int(1)]),
            "somethingNew": .bool(true),
        ])
        let info = try await GatewayWorkspace(fake).info()
        XCTAssertEqual(fake.calls.map(\.method), ["_acpcode/productivity/info"])
        XCTAssertEqual(info.workspaceProjectId, "ws1")
        XCTAssertEqual(info.workspacePath, "/Users/me/Workspace")
        XCTAssertEqual(info.runner, "assistant")
        XCTAssertEqual(info.shellRunner, "assistant-shell")
        XCTAssertEqual(info.timezone, "Europe/London")
        XCTAssertEqual(info.workingHours, ["09:00", "18:00"])
        XCTAssertEqual(info.approvals, 2)
        XCTAssertEqual(info.openTasks, 0)
        XCTAssertEqual(info.failedRoutines, 1)
    }

    func testInfoWithMissingWorkspaceIsAnInvalidResponse() async {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/productivity/info"] = .object(["runner": .string("assistant")])
        do {
            _ = try await GatewayWorkspace(fake).info()
            XCTFail("expected invalidResponse")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .invalidResponse("workspace"))
        }
    }

    // MARK: - rules/list

    // MARK: - rules/get

    // MARK: - rules/set

    func testStaleRevisionWithoutACurrentRevisionKeepsNil() {
        let mapped = GatewayProductivityError.from(code: -32001, message: "stale", data: .object(["reason": .string("stale_revision")]))
        XCTAssertEqual(mapped, .staleRevision(current: nil))
    }

    func testFullScopeAndMissingBlockErrorsAreTyped() {
        XCTAssertEqual(GatewayProductivityError.from(code: -32003, message: "x", data: nil), .notFullScope)
        XCTAssertEqual(GatewayProductivityError.from(code: -32601, message: "Method not found", data: nil), .notAvailable)
    }

    func testUnknownReasonKeepsCodeMessageAndReason() {
        let mapped = GatewayProductivityError.from(code: -32602, message: "rule must be runs, asks or off", data: nil)
        XCTAssertEqual(mapped, .rpc(code: -32602, message: "rule must be runs, asks or off", reason: nil))
        let other = GatewayProductivityError.from(code: -32001, message: "rule", data: .object(["reason": .string("rule_refused")]))
        XCTAssertEqual(other, .rpc(code: -32001, message: "rule", reason: "rule_refused"))
    }

    func testRpcErrorWithDataIsMappedThroughTheClient() async {
        let fake = WorkspaceFakeGateway()
        fake.error = refusal(-32602, "unknown server", reason: "unknown_server")
        do {
            _ = try await GatewayWorkspace(fake).rules(serverId: String(repeating: "a", count: 32))
            XCTFail("expected unknownServer")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .unknownServer)
        }
    }

    func testDisconnectIsTyped() async {
        let fake = WorkspaceFakeGateway()
        fake.error = ACPServiceError.disconnected
        do {
            _ = try await GatewayWorkspace(fake).info()
            XCTFail("expected disconnected")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .disconnected)
        }
    }

    // MARK: - proposals/list and get

    private func proposalRow(_ id: String, state: String = "pending", rehearsal: Bool = false) -> ACP.Value {
        .object([
            "id": .string(id), "state": .string(state), "runId": .string("run1"), "routineId": .string("r1"),
            "sessionId": .string(""), "serverId": .string(String(repeating: "a", count: 32)), "tool": .string("send_mail"),
            "revision": .int(2), "argsHash": .string(String(repeating: "f", count: 64)), "summary": .string("Reply to Pat"),
            "rehearsal": .bool(rehearsal), "created": .string(stamp), "expires": .string(stamp),
        ])
    }

    func testProposalsListSendsFiltersAndDecodesRows() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/proposals/list"] = .object(["proposals": .array([
            proposalRow("0123456789abcdef"),
            proposalRow("fedcba9876543210", state: "someday"),
        ])])
        let rows = try await GatewayWorkspace(fake).proposals(state: .pending, routineId: "r1")
        XCTAssertEqual(fake.calls.first?.params, .object(["state": .string("pending"), "routineId": .string("r1")]))
        XCTAssertEqual(rows.count, 2)
        XCTAssertEqual(rows[0].id, "0123456789abcdef")
        XCTAssertEqual(rows[0].state, .pending)
        XCTAssertTrue(rows[0].canApprove)
        XCTAssertNil(rows[0].args)
        XCTAssertEqual(rows[0].summary, "Reply to Pat")
        XCTAssertEqual(rows[0].revision, 2)
        // An unrecognised state is never approvable (the strictest meaning).
        XCTAssertEqual(rows[1].state, .unrecognised("someday"))
        XCTAssertFalse(rows[1].canApprove)
    }

    func testProposalsListWithNoFiltersSendsEmptyParams() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/proposals/list"] = .object(["proposals": .array([])])
        let rows = try await GatewayWorkspace(fake).proposals()
        XCTAssertEqual(rows, [])
        XCTAssertEqual(fake.calls.first?.params, .object([:]))
    }

    func testRehearsalRowCannotBeApproved() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/proposals/list"] = .object(["proposals": .array([proposalRow("0123456789abcdef", rehearsal: true)])])
        let rows = try await GatewayWorkspace(fake).proposals()
        XCTAssertTrue(rows[0].rehearsal)
        XCTAssertFalse(rows[0].canApprove)
    }

    func testProposalGetCarriesArgumentsAndKeepsIntegerLiterals() async throws {
        let json = #"{"args":{"count":42,"ratio":1.5,"big":9007199254740993,"to":"pat@example.com"},"source":{"quote":"hi"}}"#
        let parsed = try JSONDecoder().decode(ACP.Value.self, from: Data(json.utf8))
        let fake = WorkspaceFakeGateway()
        var proposal = proposalRow("0123456789abcdef")
        if case .object(var object) = proposal, case .object(let args)? = parsed["args"] {
            object["args"] = .object(args)
            object["source"] = parsed["source"]
            proposal = .object(object)
        }
        fake.results["_acpcode/proposals/get"] = .object(["proposal": proposal])
        let detail = try await GatewayWorkspace(fake).proposal(id: "0123456789abcdef")
        XCTAssertEqual(fake.calls.first?.params, .object(["id": .string("0123456789abcdef")]))
        XCTAssertEqual(detail.args?["count"], .int(42))
        XCTAssertEqual(detail.args?["ratio"], .double(1.5))
        XCTAssertEqual(detail.args?["big"], .int(9_007_199_254_740_993))
        XCTAssertEqual(detail.args?["to"], .string("pat@example.com"))
        XCTAssertEqual(detail.source?["quote"], .string("hi"))
    }

    func testProposalGetWithNullArgsIsNil() async throws {
        let fake = WorkspaceFakeGateway()
        var proposal = proposalRow("0123456789abcdef", state: "expired")
        if case .object(var object) = proposal {
            object["args"] = .null
            proposal = .object(object)
        }
        fake.results["_acpcode/proposals/get"] = .object(["proposal": proposal])
        let detail = try await GatewayWorkspace(fake).proposal(id: "0123456789abcdef")
        XCTAssertNil(detail.args)
        XCTAssertEqual(detail.state, .expired)
    }

    func testUnknownProposalIsTyped() async {
        let fake = WorkspaceFakeGateway()
        fake.error = refusal(-32602, "unknown proposal", reason: "unknown_proposal")
        do {
            _ = try await GatewayWorkspace(fake).proposal(id: "0123456789abcdef")
            XCTFail("expected unknownProposal")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .unknownProposal)
        }
    }

    // MARK: - approve and discard

    func testApproveSendsExactKeysAndDecodesResults() async throws {
        let hash = String(repeating: "e", count: 64)
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/proposals/approve"] = .object(["results": .array([
            .object(["id": .string("0123456789abcdef"), "state": .string("executed")]),
            .object(["id": .string("fedcba9876543210"), "state": .string("pending"), "reason": .string("changed")]),
        ])])
        let results = try await GatewayWorkspace(fake).approve([
            GatewayProposalApproval(id: "0123456789abcdef", argsHash: hash),
            GatewayProposalApproval(id: "fedcba9876543210", argsHash: hash),
        ])
        XCTAssertEqual(fake.calls.first?.params, .object(["items": .array([
            .object(["id": .string("0123456789abcdef"), "argsHash": .string(hash)]),
            .object(["id": .string("fedcba9876543210"), "argsHash": .string(hash)]),
        ])]))
        XCTAssertEqual(results.count, 2)
        XCTAssertEqual(results[0].state, .executed)
        XCTAssertNil(results[0].reason)
        XCTAssertEqual(results[1].state, .pending)
        XCTAssertEqual(results[1].reason, "changed")
    }

    func testApproveBatchRefusalIsTyped() async {
        let fake = WorkspaceFakeGateway()
        fake.error = refusal(-32602, "unknown proposal", reason: "unknown_proposal")
        do {
            _ = try await GatewayWorkspace(fake).approve([GatewayProposalApproval(id: "x", argsHash: String(repeating: "e", count: 64))])
            XCTFail("expected unknownProposal")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .unknownProposal)
        }
    }

    func testDiscardSendsIdsAndDecodesResults() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/proposals/discard"] = .object(["results": .array([
            .object(["id": .string("0123456789abcdef"), "state": .string("discarded")]),
        ])])
        let results = try await GatewayWorkspace(fake).discard(ids: ["0123456789abcdef"])
        XCTAssertEqual(fake.calls.first?.params, .object(["ids": .array([.string("0123456789abcdef")])]))
        XCTAssertEqual(results, [GatewayProposalResult(id: "0123456789abcdef", state: .discarded, reason: nil)])
    }

    // MARK: - edit

    func testEditSendsArgumentsAndReturnsTheNewRevision() async throws {
        let hash = String(repeating: "d", count: 64)
        let fake = WorkspaceFakeGateway()
        var proposal = proposalRow("0123456789abcdef")
        if case .object(var object) = proposal {
            object["revision"] = .int(3)
            object["args"] = .object(["to": .string("sam@example.com")])
            proposal = .object(object)
        }
        fake.results["_acpcode/proposals/edit"] = .object(["proposal": proposal])
        let edited = try await GatewayWorkspace(fake).edit(
            id: "0123456789abcdef", argsHash: hash, args: ["to": .string("sam@example.com")]
        )
        XCTAssertEqual(fake.calls.first?.params, .object([
            "id": .string("0123456789abcdef"),
            "argsHash": .string(hash),
            "args": .object(["to": .string("sam@example.com")]),
        ]))
        XCTAssertEqual(edited.revision, 3)
        XCTAssertEqual(edited.args?["to"], .string("sam@example.com"))
    }

    func testEditRefusalsAreTyped() async {
        let cases: [(ACPServiceError, GatewayProductivityError)] = [
            (refusal(-32602, "bad", reason: "invalid_args"), .invalidArguments),
            (refusal(-32001, "decided", reason: "already_decided"), .alreadyDecided),
            (refusal(-32001, "expired", reason: "expired"), .expired),
            (refusal(-32001, "changed", reason: "changed"), .changed),
            (refusal(-32602, "unknown", reason: "unknown_proposal"), .unknownProposal),
        ]
        for (error, expected) in cases {
            let fake = WorkspaceFakeGateway()
            fake.error = error
            do {
                _ = try await GatewayWorkspace(fake).edit(id: "0123456789abcdef", argsHash: String(repeating: "d", count: 64), args: [:])
                XCTFail("expected \(expected)")
            } catch {
                XCTAssertEqual(error as? GatewayProductivityError, expected)
            }
        }
    }

    func testReviewRequiredRefusalFromTheGatewayIsTyped() {
        let mapped = GatewayProductivityError.from(code: -32001, message: "send", data: .object(["reason": .string("review_required")]))
        XCTAssertEqual(mapped, .reviewRequired)
    }

    func testApproveInProgressResultKeepsItsReason() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/proposals/approve"] = .object(["results": .array([
            .object(["id": .string("0123456789abcdef"), "state": .string("executing"), "reason": .string("in_progress")]),
        ])])
        let results = try await GatewayWorkspace(fake).approve([GatewayProposalApproval(id: "0123456789abcdef", argsHash: String(repeating: "e", count: 64))])
        XCTAssertEqual(results[0].state, .executing)
        XCTAssertEqual(results[0].reason, "in_progress")
    }
}
