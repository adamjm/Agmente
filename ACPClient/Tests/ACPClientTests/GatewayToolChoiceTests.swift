import XCTest
import ACP
@testable import ACPClient

/// The one-choice tool rules (simplify-build-plan 4.1, D-178): every rules result decodes, unknown wire values fall to
/// the strictest meaning, `allow` always carries its reason, and an `ask` or `allow` is never sent without the hash
/// the owner was shown. Also the refusals the app names for the act and rules calls.
private final class ChoiceFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        return results[method] ?? .null
    }
}

final class GatewayToolChoiceTests: XCTestCase {
    private let serverId = String(repeating: "c", count: 32)

    func testChoiceDecodesOffAskAllowAndAnyOtherValueToOff() {
        XCTAssertEqual(GatewayToolChoice(wire: "allow"), .allow)
        XCTAssertEqual(GatewayToolChoice(wire: "ask"), .ask)
        XCTAssertEqual(GatewayToolChoice(wire: "off"), .off)
        XCTAssertEqual(GatewayToolChoice(wire: "runs"), .off)
        XCTAssertEqual(GatewayToolChoice(wire: ""), .off)
    }

    func testAllowCarriesItsReasonOnTheWire() {
        XCTAssertEqual(GatewayToolChoiceChange.allow(.reads).because, .reads)
        XCTAssertEqual(GatewayToolChoiceChange.allow(.undoable).because, .undoable)
        XCTAssertNil(GatewayToolChoiceChange.ask.because)
        XCTAssertNil(GatewayToolChoiceChange.off.because)
        XCTAssertEqual(GatewayToolChoiceChange.allow(.reads).choice, .allow)
    }

    func testServerStateDecodesOkAndOfflineAndAnyOtherValueToUnknown() {
        XCTAssertEqual(GatewayRuleServerState(wire: "ok"), .ok)
        XCTAssertEqual(GatewayRuleServerState(wire: "offline"), .offline)
        XCTAssertEqual(GatewayRuleServerState(wire: "down"), .unknown)
    }

    func testRulesListReadsTheFourCountsAndIgnoresUnknownFields() async throws {
        let fake = ChoiceFakeGateway()
        fake.results["_acpcode/mcp/rules/list"] = .object(["servers": .array([
            .object([
                "id": .string(serverId), "name": .string("mail"), "state": .string("ok"),
                "since": .string("2026-12-23T09:00:00.000Z"),
                "counts": .object(["allow": .int(2), "ask": .int(1), "off": .int(1), "new": .int(3), "extra": .int(9)]),
                "usedBy": .array([]), "futureField": .string("x"),
            ]),
        ])])
        let servers = try await GatewayWorkspace(fake).rulesServers()
        XCTAssertEqual(servers.count, 1)
        XCTAssertEqual(servers[0].state, .ok)
        XCTAssertEqual(servers[0].counts, GatewayRuleCounts(allow: 2, ask: 1, off: 1, new: 3))
    }

    func testRulesGetDecodesChoiceNewAndCanAllow() async throws {
        let fake = ChoiceFakeGateway()
        fake.results["_acpcode/mcp/rules/get"] = .object([
            "revision": .int(7),
            "tools": .array([
                .object([
                    "name": .string("search"), "title": .string("Search"), "description": .string("Finds mail"),
                    "inputSchema": .string("{}"), "schemaHash": .string("abc"), "choice": .string("allow"),
                    "isNew": .bool(false), "canAllow": .bool(true),
                ]),
                .object([
                    "name": .string("send_mail"), "choice": .string("ask"), "isNew": .bool(true), "canAllow": .bool(false),
                ]),
            ]),
        ])
        let set = try await GatewayWorkspace(fake).rules(serverId: serverId)
        XCTAssertEqual(set.revision, 7)
        XCTAssertEqual(set.tools[0].choice, .allow)
        XCTAssertEqual(set.tools[0].schemaHash, "abc")
        XCTAssertTrue(set.tools[0].canAllow)
        XCTAssertFalse(set.tools[0].isNew)
        XCTAssertEqual(set.tools[1].choice, .ask)
        XCTAssertTrue(set.tools[1].isNew)
        XCTAssertFalse(set.tools[1].canAllow)
        XCTAssertEqual(set.tools[1].title, "")
    }

    func testRulesSetSendsChoiceBecauseAndHashOnlyWhenSet() async throws {
        let fake = ChoiceFakeGateway()
        fake.results["_acpcode/mcp/rules/set"] = .object(["revision": .int(8)])
        let revision = try await GatewayWorkspace(fake).setRules(serverId: serverId, revision: 7, tools: [
            GatewayRuleChange(name: "search", change: .allow(.reads), reviewedHash: "abc"),
            GatewayRuleChange(name: "old", change: .off),
        ])
        XCTAssertEqual(revision, 8)
        let params = fake.calls.first?.params
        let tools = params?["tools"]?.arrayValue ?? []
        XCTAssertEqual(params?["revision"]?.intValue, 7)
        XCTAssertEqual(tools.count, 2)
        XCTAssertEqual(tools[0]["choice"]?.stringValue, "allow")
        XCTAssertEqual(tools[0]["because"]?.stringValue, "reads")
        XCTAssertEqual(tools[0]["reviewedHash"]?.stringValue, "abc")
        XCTAssertEqual(tools[1]["choice"]?.stringValue, "off")
        XCTAssertNil(tools[1]["because"])
        XCTAssertNil(tools[1]["reviewedHash"])
        XCTAssertNil(tools[1]["rule"])
        XCTAssertNil(tools[1]["class"])
        XCTAssertNil(tools[1]["reversible"])
    }

    func testRulesSetWithAskAndNoHashIsRefusedBeforeAnyCall() async {
        let fake = ChoiceFakeGateway()
        do {
            _ = try await GatewayWorkspace(fake).setRules(serverId: serverId, revision: 1, tools: [
                GatewayRuleChange(name: "search", change: .ask),
            ])
            XCTFail("expected reviewRequired")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .reviewRequired)
        }
        XCTAssertTrue(fake.calls.isEmpty)
    }

    // MARK: - setDefault (simplify 4.1)

    func testSetDefaultSendsOnlyTheIdAndTheSwitch() async throws {
        let fake = ChoiceFakeGateway()
        fake.results["_acpcode/mcp/servers/setDefault"] = .object(["id": .string(serverId), "defaultEnabled": .bool(true)])
        let now = try await GatewayWorkspace(fake).setServerDefault(serverId: serverId, enabled: true)
        XCTAssertTrue(now)
        XCTAssertEqual(fake.calls.map(\.method), ["_acpcode/mcp/servers/setDefault"])
        XCTAssertEqual(fake.calls.first?.params, .object(["id": .string(serverId), "enabled": .bool(true)]))
    }

    func testSetDefaultWithoutTheStoredSwitchIsAnInvalidResponse() async {
        let fake = ChoiceFakeGateway()
        fake.results["_acpcode/mcp/servers/setDefault"] = .object(["id": .string(serverId)])
        do {
            _ = try await GatewayWorkspace(fake).setServerDefault(serverId: serverId, enabled: false)
            XCTFail("expected invalidResponse")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .invalidResponse("defaultEnabled"))
        }
    }

    func testRulesRefusalsMapToTheirCases() {
        let reasons: [(String, GatewayProductivityError)] = [
            ("send_cannot_run", .sendCannotRun), ("changed", .changed), ("review_required", .reviewRequired),
            ("unknown_tool", .unknownTool), ("unknown_server", .unknownServer),
        ]
        for (reason, expected) in reasons {
            let error = GatewayProductivityError.from(code: -32001, message: "no", data: .object(["reason": .string(reason)]))
            XCTAssertEqual(error, expected, reason)
        }
        let stale = GatewayProductivityError.from(code: -32001, message: "no", data: .object(["reason": .string("stale_revision"), "revision": .int(9)]))
        XCTAssertEqual(stale, .staleRevision(current: 9))
    }

    func testRulesListReadsWhoUsesAServerAndItsSignInHelp() async throws {
        let fake = ChoiceFakeGateway()
        fake.results["_acpcode/mcp/rules/list"] = .object(["servers": .array([
            .object([
                "id": .string(serverId), "name": .string("mail"), "state": .string("unknown"),
                "usedBy": .array([.object(["routineId": .string("r1"), "name": .string("Morning")])]),
                "signInHelp": .string("Sign in to Mail first."),
            ]),
            .object(["id": .string(String(repeating: "b", count: 32))]),
        ])])
        let servers = try await GatewayWorkspace(fake).rulesServers()
        XCTAssertEqual(servers[0].usedBy, [GatewayRoutineRef(routineId: "r1", name: "Morning")])
        XCTAssertEqual(servers[0].signInHelp, "Sign in to Mail first.")
        XCTAssertNil(servers[1].signInHelp)
        XCTAssertEqual(servers[1].usedBy, [])
        XCTAssertEqual(servers[1].counts, GatewayRuleCounts(allow: 0, ask: 0, off: 0, new: 0))
    }

    /// A tool the gateway says little about is off and cannot be allowed.
    func testAToolWithMissingFieldsIsOffAndCannotBeAllowed() async throws {
        let fake = ChoiceFakeGateway()
        fake.results["_acpcode/mcp/rules/get"] = .object([
            "revision": .int(1), "tools": .array([.object(["name": .string("bare")])]),
        ])
        let set = try await GatewayWorkspace(fake).rules(serverId: serverId)
        XCTAssertEqual(set.tools[0].choice, .off)
        XCTAssertFalse(set.tools[0].canAllow)
        XCTAssertFalse(set.tools[0].isNew)
    }

    func testRulesSetWithAllowAndNoHashIsRefusedBeforeAnyCall() async {
        let fake = ChoiceFakeGateway()
        do {
            _ = try await GatewayWorkspace(fake).setRules(serverId: serverId, revision: 1, tools: [
                GatewayRuleChange(name: "search", change: .allow(.undoable)),
            ])
            XCTFail("expected reviewRequired")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .reviewRequired)
        }
        XCTAssertTrue(fake.calls.isEmpty)
    }

    func testMissingServersKeyIsAnInvalidResponse() async {
        let fake = ChoiceFakeGateway()
        fake.results["_acpcode/mcp/rules/list"] = .object([:])
        do {
            _ = try await GatewayWorkspace(fake).rulesServers()
            XCTFail("expected invalidResponse")
        } catch {
            XCTAssertEqual(error as? GatewayProductivityError, .invalidResponse("servers"))
        }
    }

    func testNeedsReasonRefusalIsNamed() {
        let error = GatewayProductivityError.from(code: -32001, message: "no", data: .object(["reason": .string("needs_reason")]))
        XCTAssertEqual(error, .needsReason)
        XCTAssertFalse(error.message.isEmpty)
    }

    func testIrreversibleActRefusalStaysAnRpcWithItsReason() {
        let error = GatewayProductivityError.from(code: -32001, message: "irreversible", data: .object(["reason": .string("irreversible")]))
        XCTAssertEqual(error, .rpc(code: -32001, message: "irreversible", reason: "irreversible"))
    }

    func testProjectOwnMcpIsReadAndDefaultsOff() throws {
        let on = try JSONDecoder().decode(GatewayProject.self, from: Data(#"{"id":"p","name":"n","path":"/p","ownMcp":true}"#.utf8))
        let off = try JSONDecoder().decode(GatewayProject.self, from: Data(#"{"id":"p","name":"n","path":"/p"}"#.utf8))
        XCTAssertTrue(on.ownMcp)
        XCTAssertFalse(off.ownMcp)
    }
}
