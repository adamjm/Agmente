import XCTest
import ACP
@testable import ACPClient

/// Client types for the tool rules (PLAN 11.2, D-140): every rules result decodes, unknown wire values fall to the
/// strictest meaning, and unknown extra fields are ignored. Complements the call-level cases in GatewayWorkspaceTests.
private final class RulesFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]
    var error: Error?

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        if let error { throw error }
        return results[method] ?? .null
    }
}

final class GatewayToolRulesTests: XCTestCase {
    private let serverId = String(repeating: "c", count: 32)

    func testClassDecodesReadAndChangeAndAnyOtherValueToSend() {
        XCTAssertEqual(GatewayToolClass(wire: "read"), .read)
        XCTAssertEqual(GatewayToolClass(wire: "change"), .change)
        XCTAssertEqual(GatewayToolClass(wire: "send"), .send)
        XCTAssertEqual(GatewayToolClass(wire: ""), .send)
        XCTAssertEqual(GatewayToolClass(wire: "READ"), .send)
        XCTAssertEqual(GatewayToolClass(wire: "delete"), .send)
    }

    func testRuleDecodesRunsAndAsksAndAnyOtherValueToOff() {
        XCTAssertEqual(GatewayToolRule(wire: "runs"), .runs)
        XCTAssertEqual(GatewayToolRule(wire: "asks"), .asks)
        XCTAssertEqual(GatewayToolRule(wire: "off"), .off)
        XCTAssertEqual(GatewayToolRule(wire: ""), .off)
        XCTAssertEqual(GatewayToolRule(wire: "allow"), .off)
    }

    func testServerStateDecodesOkAndOfflineAndAnyOtherValueToUnknown() {
        XCTAssertEqual(GatewayRuleServerState(wire: "ok"), .ok)
        XCTAssertEqual(GatewayRuleServerState(wire: "offline"), .offline)
        XCTAssertEqual(GatewayRuleServerState(wire: "unknown"), .unknown)
        XCTAssertEqual(GatewayRuleServerState(wire: "online"), .unknown)
    }

    func testWireRoundTripKeepsTheValuesTheGatewaySends() {
        for cls in [GatewayToolClass.read, .change, .send] {
            XCTAssertEqual(GatewayToolClass(wire: cls.wire), cls)
        }
        for rule in [GatewayToolRule.runs, .asks, .off] {
            XCTAssertEqual(GatewayToolRule(wire: rule.wire), rule)
        }
    }

    func testRulesListIgnoresUnknownExtraFields() async throws {
        let fake = RulesFakeGateway()
        fake.results["_acpcode/mcp/rules/list"] = .object(["servers": .array([
            .object([
                "id": .string(serverId), "name": .string("mail"), "state": .string("ok"),
                "since": .string("2026-12-23T09:00:00.000Z"),
                "counts": .object(["runs": .int(2), "asks": .int(0), "off": .int(1), "extra": .int(9)]),
                "toReview": .int(0), "usedBy": .array([]), "futureField": .string("x"),
            ]),
        ])])
        let servers = try await GatewayWorkspace(fake).rulesServers()
        XCTAssertEqual(servers.count, 1)
        XCTAssertEqual(servers[0].state, .ok)
        XCTAssertEqual(servers[0].since, "2026-12-23T09:00:00.000Z")
        XCTAssertEqual(servers[0].counts, GatewayRuleCounts(runs: 2, asks: 0, off: 1))
    }

    func testRulesGetDecodesEveryToolFieldAndUnknownClassIsSend() async throws {
        let fake = RulesFakeGateway()
        fake.results["_acpcode/mcp/rules/get"] = .object([
            "revision": .int(7),
            "tools": .array([
                .object([
                    "name": .string("search"), "title": .string("Search"), "description": .string("Finds mail"),
                    "inputSchema": .string("{}"), "schemaHash": .string("abc"), "class": .string("read"),
                    "rule": .string("runs"), "reviewed": .bool(true), "changed": .bool(false), "new": .bool(false),
                ]),
                .object([
                    "name": .string("send_mail"), "class": .string("weird"), "rule": .string("weird"),
                    "reviewed": .bool(false), "changed": .bool(true), "new": .bool(false),
                ]),
            ]),
        ])
        let set = try await GatewayWorkspace(fake).rules(serverId: serverId)
        XCTAssertEqual(set.revision, 7)
        XCTAssertEqual(set.tools.count, 2)
        XCTAssertEqual(set.tools[0].toolClass, .read)
        XCTAssertEqual(set.tools[0].rule, .runs)
        XCTAssertEqual(set.tools[0].schemaHash, "abc")
        XCTAssertTrue(set.tools[0].isReviewed)
        XCTAssertFalse(set.tools[0].isChanged)
        XCTAssertEqual(set.tools[1].toolClass, .send)
        XCTAssertEqual(set.tools[1].rule, .off)
        XCTAssertTrue(set.tools[1].isChanged)
        XCTAssertEqual(set.tools[1].title, "")
    }

    func testRulesSetSendsReviewedHashOnlyForNonOffRules() async throws {
        let fake = RulesFakeGateway()
        fake.results["_acpcode/mcp/rules/set"] = .object(["revision": .int(8)])
        let revision = try await GatewayWorkspace(fake).setRules(serverId: serverId, revision: 7, tools: [
            GatewayRuleChange(name: "search", rule: .runs, toolClass: .read, reviewedHash: "abc"),
            GatewayRuleChange(name: "old", rule: .off),
        ])
        XCTAssertEqual(revision, 8)
        let params = fake.calls.first?.params
        let tools = params?["tools"]?.arrayValue ?? []
        XCTAssertEqual(params?["revision"]?.intValue, 7)
        XCTAssertEqual(tools.count, 2)
        XCTAssertEqual(tools[0]["reviewedHash"]?.stringValue, "abc")
        XCTAssertEqual(tools[0]["class"]?.stringValue, "read")
        XCTAssertNil(tools[1]["reviewedHash"])
        XCTAssertNil(tools[1]["class"])
    }

    func testRulesSetWithRunsAndNoHashIsRefusedBeforeAnyCall() async {
        let fake = RulesFakeGateway()
        do {
            _ = try await GatewayWorkspace(fake).setRules(serverId: serverId, revision: 1, tools: [
                GatewayRuleChange(name: "search", rule: .asks),
            ])
            XCTFail("expected reviewRequired")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .reviewRequired)
        }
        XCTAssertTrue(fake.calls.isEmpty)
    }

    func testMissingServersKeyIsAnInvalidResponse() async {
        let fake = RulesFakeGateway()
        fake.results["_acpcode/mcp/rules/list"] = .object([:])
        do {
            _ = try await GatewayWorkspace(fake).rulesServers()
            XCTFail("expected invalidResponse")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .invalidResponse("servers"))
        }
    }
}
