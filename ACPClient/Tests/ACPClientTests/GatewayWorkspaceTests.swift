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

    func testRulesListDecodesServersCountsAndSignInHelp() async throws {
        let id = String(repeating: "a", count: 32)
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/mcp/rules/list"] = .object(["servers": .array([
            .object([
                "id": .string(id), "name": .string("mail"), "state": .string("unknown"),
                "counts": .object(["runs": .int(1), "asks": .int(2), "off": .int(3)]),
                "toReview": .int(4),
                "usedBy": .array([.object(["routineId": .string("r1"), "name": .string("Morning")])]),
                "signInHelp": .string("Sign in to Mail first."),
            ]),
            .object([
                "id": .string(String(repeating: "b", count: 32)), "name": .string("calendar"), "state": .string("unknown"),
                "counts": .object(["runs": .int(0), "asks": .int(0), "off": .int(0)]),
                "toReview": .int(0), "usedBy": .array([]),
            ]),
        ])])
        let servers = try await GatewayWorkspace(fake).rulesServers()
        XCTAssertEqual(fake.calls.map(\.method), ["_acpcode/mcp/rules/list"])
        XCTAssertEqual(servers.count, 2)
        XCTAssertEqual(servers[0].id, id)
        XCTAssertEqual(servers[0].name, "mail")
        XCTAssertEqual(servers[0].state, .unknown)
        XCTAssertEqual(servers[0].counts, GatewayRuleCounts(runs: 1, asks: 2, off: 3))
        XCTAssertEqual(servers[0].toReview, 4)
        XCTAssertEqual(servers[0].usedBy, [GatewayRoutineRef(routineId: "r1", name: "Morning")])
        XCTAssertEqual(servers[0].signInHelp, "Sign in to Mail first.")
        XCTAssertNil(servers[1].signInHelp)
        XCTAssertEqual(servers[1].usedBy, [])
    }

    // MARK: - rules/get

    func testRulesGetDecodesRevisionAndToolFlags() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/mcp/rules/get"] = .object([
            "revision": .int(7),
            "tools": .array([
                .object(["name": .string("read_mail"), "title": .string(""), "class": .string("read"), "rule": .string("runs"),
                         "reviewed": .bool(true), "changed": .bool(false), "new": .bool(false)]),
                .object(["name": .string("send_mail"), "title": .string("Send"), "class": .string("send"), "rule": .string("off"),
                         "reviewed": .bool(false), "changed": .bool(true), "new": .bool(false)]),
                .object(["name": .string("new_tool"), "title": .string(""), "class": .string("change"), "rule": .string("asks"),
                         "reviewed": .bool(false), "changed": .bool(false), "new": .bool(true)]),
            ]),
        ])
        let server = String(repeating: "a", count: 32)
        let rules = try await GatewayWorkspace(fake).rules(serverId: server)
        XCTAssertEqual(fake.calls.first?.params, .object(["serverId": .string(server)]))
        XCTAssertEqual(rules.revision, 7)
        XCTAssertEqual(rules.tools.count, 3)
        XCTAssertEqual(rules.tools[0].toolClass, .read)
        XCTAssertEqual(rules.tools[0].rule, .runs)
        XCTAssertTrue(rules.tools[0].isReviewed)
        XCTAssertFalse(rules.tools[0].isChanged)
        XCTAssertTrue(rules.tools[1].isChanged)
        XCTAssertFalse(rules.tools[1].isReviewed)
        XCTAssertTrue(rules.tools[2].isNew)
        XCTAssertEqual(rules.tools[2].rule, .asks)
        XCTAssertEqual(rules.tools[2].toolClass, .change)
    }

    func testUnknownClassDecodesToSendAndUnknownRuleToOff() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/mcp/rules/get"] = .object([
            "revision": .int(1),
            "tools": .array([
                .object(["name": .string("odd"), "title": .string(""), "class": .string("admin"), "rule": .string("auto"),
                         "reviewed": .bool(true), "changed": .bool(false), "new": .bool(false)]),
                .object(["name": .string("missing"), "title": .string(""),
                         "reviewed": .bool(true), "changed": .bool(false), "new": .bool(false)]),
            ]),
        ])
        let rules = try await GatewayWorkspace(fake).rules(serverId: String(repeating: "a", count: 32))
        XCTAssertEqual(rules.tools[0].toolClass, .send)
        XCTAssertEqual(rules.tools[0].rule, .off)
        XCTAssertEqual(rules.tools[1].toolClass, .send)
        XCTAssertEqual(rules.tools[1].rule, .off)
    }

    func testWireRuleNeverDecodesToRunsWhenUnknown() {
        XCTAssertEqual(GatewayToolRule(wire: "runs"), .runs)
        XCTAssertEqual(GatewayToolRule(wire: "RUNS"), .off)
        XCTAssertEqual(GatewayToolRule(wire: ""), .off)
        XCTAssertEqual(GatewayToolClass(wire: "send"), .send)
        XCTAssertEqual(GatewayToolClass(wire: ""), .send)
    }

    // MARK: - rules/set

    func testRulesSetSendsRevisionAndOnlyTheKeysGiven() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/mcp/rules/set"] = .object(["revision": .int(8)])
        let server = String(repeating: "a", count: 32)
        let revision = try await GatewayWorkspace(fake).setRules(
            serverId: server,
            revision: 7,
            tools: [
                GatewayRuleChange(name: "read_mail", rule: .runs, reviewedHash: String(repeating: "b", count: 64)),
                GatewayRuleChange(name: "new_tool", rule: .asks, toolClass: .change, reviewedHash: String(repeating: "c", count: 64)),
            ]
        )
        XCTAssertEqual(revision, 8)
        XCTAssertEqual(fake.calls.first?.method, "_acpcode/mcp/rules/set")
        XCTAssertEqual(fake.calls.first?.params, .object([
            "serverId": .string(server),
            "revision": .int(7),
            "tools": .array([
                .object(["name": .string("read_mail"), "rule": .string("runs"), "reviewedHash": .string(String(repeating: "b", count: 64))]),
                .object(["name": .string("new_tool"), "rule": .string("asks"), "class": .string("change"),
                         "reviewedHash": .string(String(repeating: "c", count: 64))]),
            ]),
        ]))
    }

    func testRulesSetRefusalsMapToTypedCases() async {
        let cases: [(ACPServiceError, GatewayProductivityError)] = [
            (refusal(-32001, "stale", reason: "stale_revision", extra: ["revision": .int(9)]), .staleRevision(current: 9)),
            (refusal(-32001, "send", reason: "send_cannot_run"), .sendCannotRun),
            (refusal(-32001, "changed", reason: "changed"), .changed),
            (refusal(-32602, "tool", reason: "unknown_tool"), .unknownTool),
            (refusal(-32602, "server", reason: "unknown_server"), .unknownServer),
        ]
        for (error, expected) in cases {
            let fake = WorkspaceFakeGateway()
            fake.error = error
            do {
                _ = try await GatewayWorkspace(fake).setRules(serverId: String(repeating: "a", count: 32), revision: 1, tools: [])
                XCTFail("expected \(expected)")
            } catch {
                XCTAssertEqual(error as? GatewayProductivityError, expected)
            }
        }
    }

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

    func testRunsOrAsksWithoutReviewedHashIsRefusedBeforeAnyCall() async {
        let fake = WorkspaceFakeGateway()
        do {
            _ = try await GatewayWorkspace(fake).setRules(serverId: String(repeating: "a", count: 32), revision: 1,
                                                          tools: [GatewayRuleChange(name: "read_mail", rule: .asks)])
            XCTFail("expected reviewRequired")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .reviewRequired)
        }
        XCTAssertTrue(fake.calls.isEmpty)
    }

    func testOffWithoutReviewedHashIsAllowed() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/mcp/rules/set"] = .object(["revision": .int(2)])
        let revision = try await GatewayWorkspace(fake).setRules(serverId: String(repeating: "a", count: 32), revision: 1,
                                                                 tools: [GatewayRuleChange(name: "read_mail", rule: .off)])
        XCTAssertEqual(revision, 2)
        XCTAssertEqual(fake.calls.count, 1)
    }

    func testReviewRequiredRefusalFromTheGatewayIsTyped() {
        let mapped = GatewayProductivityError.from(code: -32001, message: "send", data: .object(["reason": .string("review_required")]))
        XCTAssertEqual(mapped, .reviewRequired)
    }

    func testRuleToolDecodesSchemaFieldsAndServerStateWithSince() async throws {
        let fake = WorkspaceFakeGateway()
        fake.results["_acpcode/mcp/rules/get"] = .object([
            "revision": .int(1),
            "tools": .array([.object([
                "name": .string("read_mail"), "title": .string("Read"), "description": .string("Reads mail"),
                "inputSchema": .string("{\"type\":\"object\"}"), "schemaHash": .string(String(repeating: "9", count: 64)),
                "class": .string("read"), "rule": .string("runs"), "reviewed": .bool(true), "changed": .bool(false), "new": .bool(false),
            ])]),
        ])
        let rules = try await GatewayWorkspace(fake).rules(serverId: String(repeating: "a", count: 32))
        XCTAssertEqual(rules.tools[0].description, "Reads mail")
        XCTAssertEqual(rules.tools[0].inputSchema, "{\"type\":\"object\"}")
        XCTAssertEqual(rules.tools[0].schemaHash, String(repeating: "9", count: 64))

        fake.results["_acpcode/mcp/rules/list"] = .object(["servers": .array([.object([
            "id": .string(String(repeating: "a", count: 32)), "name": .string("mail"), "state": .string("offline"),
            "since": .string(stamp), "counts": .object(["runs": .int(0), "asks": .int(0), "off": .int(0)]),
            "toReview": .int(0), "usedBy": .array([]),
        ])])])
        let servers = try await GatewayWorkspace(fake).rulesServers()
        XCTAssertEqual(servers[0].state, .offline)
        XCTAssertEqual(servers[0].since, stamp)
        XCTAssertEqual(GatewayRuleServerState(wire: "weird"), .unknown)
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
