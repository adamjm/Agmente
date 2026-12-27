import XCTest
import ACP
@testable import ACPClient

// The session's approval setting (simplify 5): one Bool per session, "Ask me" when absent. The client sends the
// request shape for on and off, and a non-gateway server gets no key. The project switch is gone.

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

    func testAbsentAutoApproveDecodesAsAskMe() throws {
        XCTAssertFalse(try decodeSession(nil).autoApprove, "an older gateway sends no field: ask")
    }

    func testTrueAndFalseDecodeAsStored() throws {
        XCTAssertTrue(try decodeSession(#""autoApprove":true"#).autoApprove)
        XCTAssertFalse(try decodeSession(#""autoApprove":false"#).autoApprove)
    }

    func testNullAutoApproveDecodesAsAskMe() throws {
        XCTAssertFalse(try decodeSession(#""autoApprove":null"#).autoApprove)
    }

    func testAnOldProjectSwitchFieldOnTheProjectIsIgnored() throws {
        // An older gateway may still send the project's switch. The app does not read it any more.
        let project = try JSONDecoder().decode(GatewayProject.self, from: Data(#"{"id":"p","name":"P","path":"/p","autoApprove":true}"#.utf8))
        XCTAssertEqual(project.name, "P")
    }

    func testSetResultDecodesTheStoredSetting() throws {
        let on = try JSONDecoder().decode(GatewaySessionAutoApprove.self, from: Data(#"{"sessionId":"s","enabled":true,"effective":true}"#.utf8))
        XCTAssertTrue(on.enabled)
        let off = try JSONDecoder().decode(GatewaySessionAutoApprove.self, from: Data(#"{"sessionId":"s","enabled":false}"#.utf8))
        XCTAssertFalse(off.enabled)
        let missing = try JSONDecoder().decode(GatewaySessionAutoApprove.self, from: Data(#"{"sessionId":"s","enabled":null}"#.utf8))
        XCTAssertFalse(missing.enabled, "null reads as ask me")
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
        fake.results["_acpcode/sessions/setAutoApprove"] = .object(["sessionId": .string("s"), "enabled": .bool(true)])
        let client = GatewayClient(fake)
        let result = try await client.setSessionAutoApprove(sessionId: "s", enabled: true)
        XCTAssertEqual(fake.calls.last?.method, "_acpcode/sessions/setAutoApprove")
        let params = try sentParams(fake)
        XCTAssertEqual(params["sessionId"], .string("s"))
        XCTAssertEqual(params["enabled"], .bool(true))
        XCTAssertTrue(result.enabled)
    }

    func testSetOffSendsFalse() async throws {
        let fake = AutoApproveFakeGateway()
        fake.results["_acpcode/sessions/setAutoApprove"] = .object(["sessionId": .string("s"), "enabled": .bool(false)])
        let client = GatewayClient(fake)
        _ = try await client.setSessionAutoApprove(sessionId: "s", enabled: false)
        XCTAssertEqual(try sentParams(fake)["enabled"], .bool(false))
    }

    // MARK: session creation

    func testCreateSessionSendsAutoApproveOnlyWhenActingWithoutAsking() async throws {
        let fake = AutoApproveFakeGateway()
        fake.results["_acpcode/sessions/create"] = .object(["sessionId": .string("s"), "turnId": .string("t"), "status": .string("accepted")])
        let client = GatewayClient(fake)

        _ = try await client.createSession(cwd: "/p", prompt: "hi", autoApprove: true)
        XCTAssertEqual(try sentParams(fake)["autoApprove"], .bool(true))

        _ = try await client.createSession(cwd: "/p", prompt: "hi")
        XCTAssertNil(try sentParams(fake)["autoApprove"], "ask me is the default: nothing is sent")
    }

    // MARK: session/new _meta

    /// "Ask me" is said out loud, so an older gateway's project switch cannot turn it into acting.
    func testMetaSaysAskMeOrActForAGatewayServer() {
        XCTAssertEqual(GatewayAutoApproveMeta.sessionNewMeta(isGateway: true, enabled: true)[GatewayAutoApproveMeta.metaKey], .bool(true))
        XCTAssertEqual(GatewayAutoApproveMeta.sessionNewMeta(isGateway: true, enabled: false)[GatewayAutoApproveMeta.metaKey], .bool(false))
    }

    func testNonGatewayServerGetsNoAutoApproveKey() {
        XCTAssertTrue(GatewayAutoApproveMeta.sessionNewMeta(isGateway: false, enabled: true).isEmpty)
        XCTAssertTrue(GatewayAutoApproveMeta.sessionNewMeta(isGateway: false, enabled: false).isEmpty)
    }

    // MARK: runners (one Assistant, simplify 5)

    func testShellOfIsReadAndAnEmptyValueIsNil() throws {
        let shell = try JSONDecoder().decode(GatewayRunner.self, from: Data(#"{"id":"assistant-shell","name":"Assistant","shellOf":"assistant"}"#.utf8))
        XCTAssertEqual(shell.shellOf, "assistant")
        let plain = try JSONDecoder().decode(GatewayRunner.self, from: Data(#"{"id":"bob","name":"Bob","shellOf":""}"#.utf8))
        XCTAssertNil(plain.shellOf, "an empty value is no shell variant")
        let old = try JSONDecoder().decode(GatewayRunner.self, from: Data(#"{"id":"bob","name":"Bob"}"#.utf8))
        XCTAssertNil(old.shellOf, "an older gateway sends none")
    }
}
