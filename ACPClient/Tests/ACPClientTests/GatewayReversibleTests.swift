import XCTest
import ACP
@testable import ACPClient

/// The per-tool `reversible` flag (gateway contract, D-140 and the reversible rule): decoding, what `rules/set`
/// sends, the review the gateway needs before a tool is marked reversible, and the refusals the app names.
private final class ReversibleFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]
    var error: Error?

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        if let error { throw error }
        return results[method] ?? .null
    }
}

final class GatewayReversibleTests: XCTestCase {
    private let serverId = String(repeating: "d", count: 32)

    func testReversibleIsReadWhenTheGatewaySendsIt() async throws {
        let fake = ReversibleFakeGateway()
        fake.results["_acpcode/mcp/rules/get"] = .object([
            "revision": .int(3),
            "tools": .array([
                .object(["name": .string("archive"), "class": .string("change"), "rule": .string("asks"),
                         "reviewed": .bool(true), "reversible": .bool(true)]),
                .object(["name": .string("delete"), "class": .string("send"), "rule": .string("off"),
                         "reviewed": .bool(true), "reversible": .bool(false)]),
            ]),
        ])
        let set = try await GatewayWorkspace(fake).rules(serverId: serverId)
        XCTAssertTrue(set.tools[0].reversible)
        XCTAssertTrue(set.tools[0].reportsReversible)
        XCTAssertFalse(set.tools[1].reversible)
        XCTAssertTrue(set.tools[1].reportsReversible)
    }

    func testAnOlderGatewayWithoutTheFieldReadsAsNotReversibleAndNotReporting() async throws {
        let fake = ReversibleFakeGateway()
        fake.results["_acpcode/mcp/rules/get"] = .object([
            "revision": .int(1),
            "tools": .array([
                .object(["name": .string("search"), "class": .string("read"), "rule": .string("runs"),
                         "reviewed": .bool(true)]),
                .object(["name": .string("odd"), "class": .string("read"), "rule": .string("off"),
                         "reviewed": .bool(true), "reversible": .null]),
            ]),
        ])
        let set = try await GatewayWorkspace(fake).rules(serverId: serverId)
        for tool in set.tools {
            XCTAssertFalse(tool.reversible)
            XCTAssertFalse(tool.reportsReversible)
        }
    }

    func testSetRulesSendsReversibleOnlyWhenTheCallerSetsIt() async throws {
        let fake = ReversibleFakeGateway()
        fake.results["_acpcode/mcp/rules/set"] = .object(["revision": .int(4)])
        _ = try await GatewayWorkspace(fake).setRules(serverId: serverId, revision: 3, tools: [
            GatewayRuleChange(name: "archive", rule: .runs, toolClass: nil, reviewedHash: "h1", reversible: true),
            GatewayRuleChange(name: "old", rule: .off),
        ])
        let tools = fake.calls.first?.params?["tools"]?.arrayValue ?? []
        XCTAssertEqual(tools[0]["reversible"]?.boolValue, true)
        XCTAssertNil(tools[1]["reversible"])
    }

    func testSendingReversibleFalseIsSentAsFalse() async throws {
        let fake = ReversibleFakeGateway()
        fake.results["_acpcode/mcp/rules/set"] = .object(["revision": .int(4)])
        _ = try await GatewayWorkspace(fake).setRules(serverId: serverId, revision: 3, tools: [
            GatewayRuleChange(name: "archive", rule: .asks, toolClass: .change, reviewedHash: "h1", reversible: false),
        ])
        let tools = fake.calls.first?.params?["tools"]?.arrayValue ?? []
        XCTAssertEqual(tools[0]["reversible"]?.boolValue, false)
    }

    func testTurningReversibleOnWithoutTheReviewedHashIsRefusedBeforeAnyCall() async {
        let fake = ReversibleFakeGateway()
        do {
            _ = try await GatewayWorkspace(fake).setRules(serverId: serverId, revision: 1, tools: [
                GatewayRuleChange(name: "archive", rule: .off, reversible: true),
            ])
            XCTFail("expected reviewRequired")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .reviewRequired)
        }
        XCTAssertTrue(fake.calls.isEmpty)
    }

    func testIrreversibleRunsRefusalIsNamed() {
        let error = GatewayProductivityError.from(code: -32001, message: "no", data: .object(["reason": .string("irreversible_runs")]))
        XCTAssertEqual(error, .irreversibleRuns)
        XCTAssertFalse(error.message.isEmpty)
    }

    func testIrreversibleActRefusalStaysAnRpcWithItsReason() {
        let error = GatewayProductivityError.from(code: -32001, message: "irreversible", data: .object(["reason": .string("irreversible")]))
        XCTAssertEqual(error, .rpc(code: -32001, message: "irreversible", reason: "irreversible"))
    }
}
