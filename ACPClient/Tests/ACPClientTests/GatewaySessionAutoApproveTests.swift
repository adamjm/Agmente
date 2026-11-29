import XCTest
import ACP
@testable import ACPClient

// Per-session auto-approve (D-124 amended, sub-task 4): the model decodes the tri-state, the client sends
// the request shape for on, off and inherit, and a non-gateway server gets no key.

private final class AutoApproveFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        return results[method] ?? .null
    }
}

final class GatewaySessionAutoApproveTests: XCTestCase {
    private let base = #""sessionId":"s","projectId":"p","title":null,"status":"idle","lastActivity":"2026-01-01T00:00:00.000Z","headSeq":1,"unread":0"#

    private func decodeSession(_ extra: String?) throws -> GatewaySession {
        let json = extra.map { "{" + base + "," + $0 + "}" } ?? "{" + base + "}"
        return try JSONDecoder().decode(GatewaySession.self, from: Data(json.utf8))
    }

    // MARK: decoding

    func testAbsentAutoApproveDecodesAsInherit() throws {
        XCTAssertNil(try decodeSession(nil).autoApprove, "an older gateway sends no field: inherit")
    }

    func testTrueAndFalseDecodeAsTheSessionsOwnChoice() throws {
        XCTAssertEqual(try decodeSession(#""autoApprove":true"#).autoApprove, true)
        XCTAssertEqual(try decodeSession(#""autoApprove":false"#).autoApprove, false)
    }

    func testNullAutoApproveDecodesAsInherit() throws {
        XCTAssertNil(try decodeSession(#""autoApprove":null"#).autoApprove)
    }

    func testSetResultDecodesStoredAndEffective() throws {
        let on = try JSONDecoder().decode(GatewaySessionAutoApprove.self, from: Data(#"{"sessionId":"s","enabled":true,"effective":true}"#.utf8))
        XCTAssertEqual(on.enabled, true)
        XCTAssertTrue(on.effective)
        let inherit = try JSONDecoder().decode(GatewaySessionAutoApprove.self, from: Data(#"{"sessionId":"s","enabled":null,"effective":false}"#.utf8))
        XCTAssertNil(inherit.enabled, "null is inherit")
        XCTAssertFalse(inherit.effective)
    }

    // MARK: request shape

    private func sentParams(_ fake: AutoApproveFakeGateway) throws -> [String: ACP.Value] {
        guard case let .object(params)? = fake.calls.last?.params else {
            XCTFail("no params were sent")
            return [:]
        }
        return params
    }

    func testSetOnSendsTrue() async throws {
        let fake = AutoApproveFakeGateway()
        fake.results["_acpcode/sessions/setAutoApprove"] = .object(["sessionId": .string("s"), "enabled": .bool(true), "effective": .bool(true)])
        let client = GatewayClient(fake)
        _ = try await client.setSessionAutoApprove(sessionId: "s", enabled: true)
        XCTAssertEqual(fake.calls.last?.method, "_acpcode/sessions/setAutoApprove")
        let params = try sentParams(fake)
        XCTAssertEqual(params["sessionId"], .string("s"))
        XCTAssertEqual(params["enabled"], .bool(true))
    }

    func testSetOffSendsFalse() async throws {
        let fake = AutoApproveFakeGateway()
        fake.results["_acpcode/sessions/setAutoApprove"] = .object(["sessionId": .string("s"), "enabled": .bool(false), "effective": .bool(false)])
        let client = GatewayClient(fake)
        _ = try await client.setSessionAutoApprove(sessionId: "s", enabled: false)
        XCTAssertEqual(try sentParams(fake)["enabled"], .bool(false))
    }

    func testSetInheritSendsExplicitNull() async throws {
        let fake = AutoApproveFakeGateway()
        fake.results["_acpcode/sessions/setAutoApprove"] = .object(["sessionId": .string("s"), "enabled": .null, "effective": .bool(false)])
        let client = GatewayClient(fake)
        let result = try await client.setSessionAutoApprove(sessionId: "s", enabled: nil)
        // Inherit is an explicit null on the wire, not an omitted key: the gateway reads absent differently.
        let params = try sentParams(fake)
        XCTAssertTrue(params.keys.contains("enabled"), "the key must be sent")
        XCTAssertEqual(params["enabled"], .null)
        XCTAssertNil(result.enabled)
    }

    // MARK: session creation

    func testCreateSessionSendsAutoApproveOnlyWhenChosen() async throws {
        let fake = AutoApproveFakeGateway()
        fake.results["_acpcode/sessions/create"] = .object(["sessionId": .string("s"), "turnId": .string("t"), "status": .string("accepted")])
        let client = GatewayClient(fake)

        _ = try await client.createSession(cwd: "/p", prompt: "hi", autoApprove: true)
        XCTAssertEqual(try sentParams(fake)["autoApprove"], .bool(true))

        _ = try await client.createSession(cwd: "/p", prompt: "hi", autoApprove: false)
        XCTAssertEqual(try sentParams(fake)["autoApprove"], .bool(false))

        _ = try await client.createSession(cwd: "/p", prompt: "hi")
        XCTAssertNil(try sentParams(fake)["autoApprove"], "inherit sends no key")
    }

    // MARK: session/new _meta

    func testMetaCarriesTheChoiceOnlyForAGatewayServer() {
        XCTAssertEqual(GatewayAutoApproveMeta.sessionNewMeta(isGateway: true, enabled: true)[GatewayAutoApproveMeta.metaKey], .bool(true))
        XCTAssertEqual(GatewayAutoApproveMeta.sessionNewMeta(isGateway: true, enabled: false)[GatewayAutoApproveMeta.metaKey], .bool(false))
        XCTAssertTrue(GatewayAutoApproveMeta.sessionNewMeta(isGateway: true, enabled: nil).isEmpty, "inherit adds no key")
    }

    func testNonGatewayServerGetsNoAutoApproveKeyEvenWhenChosen() {
        XCTAssertTrue(GatewayAutoApproveMeta.sessionNewMeta(isGateway: false, enabled: true).isEmpty)
        XCTAssertTrue(GatewayAutoApproveMeta.sessionNewMeta(isGateway: false, enabled: false).isEmpty)
        XCTAssertTrue(GatewayAutoApproveMeta.sessionNewMeta(isGateway: false, enabled: nil).isEmpty)
    }
}
