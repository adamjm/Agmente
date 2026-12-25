import XCTest
import ACP
@testable import ACPClient

private final class AdminFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]
    var error: Error?

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        if let error { throw error }
        return results[method] ?? .null
    }
}

private final class RecordingSigner: GatewayDeviceSigning, @unchecked Sendable {
    var messages: [Data] = []
    func sign(_ message: Data) async throws -> Data {
        messages.append(message)
        return Data([0x30, 0x06, 0x02, 0x01, 0x01, 0x02, 0x01, 0x01])
    }
}

final class GatewayMCPAdminTests: XCTestCase {
    // The same message the Go test checks (internal/devicekeys, Message).
    private let gatewayID = "0123456789abcdef0123456789abcdef"
    private let content = "0000000000000000000000000000000000000000000000000000000000000001"
    private let nonce = "00112233445566778899aabbccddeeff"

    func testSignedMessageMatchesTheGatewayFormat() {
        let msg = GatewayDeviceSignature.message(gatewayID: gatewayID, action: "step_install", contentSHA256: content,
                                                 device: "phone", nonce: nonce, expires: 1_800_000_120)
        XCTAssertEqual(String(decoding: msg ?? Data(), as: UTF8.self),
                       "acpcode-step-sig-v1\n\(gatewayID)\nstep_install\n\(content)\nphone\n\(nonce)\n1800000120")
    }

    func testMessageRefusesFieldsOutsideTheirForm() {
        XCTAssertNil(GatewayDeviceSignature.message(gatewayID: "ABC", action: "mcp_server_put", contentSHA256: content,
                                                    device: "phone", nonce: nonce, expires: 1))
        XCTAssertNil(GatewayDeviceSignature.message(gatewayID: gatewayID, action: "Put", contentSHA256: content,
                                                    device: "phone", nonce: nonce, expires: 1))
        XCTAssertNil(GatewayDeviceSignature.message(gatewayID: gatewayID, action: "mcp_server_put", contentSHA256: content,
                                                    device: "a\nb", nonce: nonce, expires: 1), "a newline never reaches the message")
    }

    func testContentHashIsSHA256OfTheExactBytes() {
        XCTAssertEqual(GatewayDeviceSignature.contentHash(""), "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
        XCTAssertEqual(GatewayDeviceSignature.contentHash("a"), "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb")
    }

    func testNonceIsSixteenBytesAsHex() {
        XCTAssertEqual(GatewayDeviceSignature.nonceHex(Array(0..<16).map { UInt8($0) }), "000102030405060708090a0b0c0d0e0f")
        XCTAssertNil(GatewayDeviceSignature.nonceHex([1, 2, 3]))
    }

    func testEntryTextIsSortedAndHoldsOnlyTheFieldsTheGatewayReads() throws {
        let draft = GatewayMCPEntryDraft(name: "Docs", transport: "http", url: "https://mcp.example.com/x", headers: [
            GatewayMCPPair(name: "Authorization", value: "Bearer made-up-token")
        ], allowedDomains: [])
        let text = draft.entryText()
        XCTAssertEqual(text, draft.entryText(), "the same draft gives the same text")
        let object = try JSONSerialization.jsonObject(with: Data(text.utf8)) as? [String: Any]
        XCTAssertEqual(object?["sandbox"] as? String, "srt")
        XCTAssertEqual(object?["transport"] as? String, "http")
        XCTAssertNil(object?["args"], "a list that is not given is left out, so the stored one is kept")
        XCTAssertNil(object?["command"])
        let headers = object?["headers"] as? [[String: String]]
        XCTAssertEqual(headers, [["name": "Authorization", "value": "Bearer made-up-token"]])
        XCTAssertLessThan(text.range(of: "\"allowedDomains\"")!.lowerBound, text.range(of: "\"name\"")!.lowerBound, "keys are sorted")
    }

    func testPairWithNoValueKeepsTheStoredValue() throws {
        let draft = GatewayMCPEntryDraft(id: "0123456789abcdef0123456789abcdef", name: "Docs", transport: "http",
                                         url: "https://mcp.example.com/x", headers: [GatewayMCPPair(name: "X-Key", value: nil)])
        let object = try JSONSerialization.jsonObject(with: Data(draft.entryText().utf8)) as? [String: Any]
        let headers = object?["headers"] as? [[String: Any]]
        XCTAssertNil(headers?.first?["value"], "no value key: the gateway keeps the stored one")
    }

    func testPutSendsTheExactTextAndASignatureForIt() async throws {
        let gw = AdminFakeGateway()
        gw.results["_acpcode/mcp/servers/put"] = .object(["id": .string("aa11bb22cc33dd44ee55ff6677889900")])
        let client = GatewayClient(gw)
        let signer = RecordingSigner()
        let text = GatewayMCPEntryDraft(name: "Docs", transport: "http", url: "https://mcp.example.com/x").entryText()
        let now = Date(timeIntervalSince1970: 1_800_000_000)

        let id = try await client.putMCPServer(entryText: text, gatewayID: gatewayID, device: "phone", nonce: nonce,
                                               now: now, signer: signer)

        XCTAssertEqual(id, "aa11bb22cc33dd44ee55ff6677889900")
        let params = try XCTUnwrap(gw.calls.first?.params)
        XCTAssertEqual(params["entry"]?.stringValue, text, "the signed text is the sent text")
        let signature = try XCTUnwrap(params["signature"])
        XCTAssertEqual(signature["nonce"]?.stringValue, nonce)
        XCTAssertEqual(signature["expires"]?.intValue, 1_800_000_120)
        XCTAssertNotNil(signature["sig"]?.stringValue)
        let signed = String(decoding: try XCTUnwrap(signer.messages.first), as: UTF8.self)
        XCTAssertEqual(signed, "acpcode-step-sig-v1\n\(gatewayID)\nmcp_server_put\n\(GatewayDeviceSignature.contentHash(text))\nphone\n\(nonce)\n1800000120")
    }

    func testDeleteSignsTheIdText() async throws {
        let gw = AdminFakeGateway()
        gw.results["_acpcode/mcp/servers/delete"] = .object(["deleted": .bool(true)])
        let signer = RecordingSigner()
        try await GatewayClient(gw).deleteMCPServer(id: "aa11bb22cc33dd44ee55ff6677889900", gatewayID: gatewayID, device: "phone",
                                                    nonce: nonce, now: Date(timeIntervalSince1970: 1_800_000_000), signer: signer)
        let signed = String(decoding: try XCTUnwrap(signer.messages.first), as: UTF8.self)
        XCTAssertTrue(signed.contains("\nmcp_server_delete\n\(GatewayDeviceSignature.contentHash("aa11bb22cc33dd44ee55ff6677889900"))\n"))
    }

    func testRefusalKeepsItsReasonAndGivesASentence() async {
        let gw = AdminFakeGateway()
        gw.error = ACPServiceError.rpcData(id: .int(1), error: ACPError.serverError(code: -32001, message: "refused"),
                                           data: .object(["reason": .string("secrets_needed")]))
        do {
            _ = try await GatewayClient(gw).putMCPServer(entryText: "{}", gatewayID: gatewayID, device: "phone", nonce: nonce,
                                                         now: Date(), signer: RecordingSigner())
            XCTFail("expected a refusal")
        } catch let error as GatewayMCPAdminError {
            XCTAssertEqual(error.sentence, "The address, program, arguments or variables changed, so enter every secret again.")
        } catch {
            XCTFail("wrong error \(error)")
        }
    }

    func testEveryKnownReasonHasItsOwnSentence() {
        let reasons = ["signature_required", "not_enrolled", "signature_expired", "signature_invalid", "nonce_reused",
                       "host_only", "secrets_needed", "secret_missing", "unknown_id", "busy"]
        for reason in reasons {
            let sentence = GatewayMCPAdminError.refused(code: -32001, message: "gateway text", reason: reason).sentence
            XCTAssertNotEqual(sentence, "gateway text", "\(reason) has a plain sentence")
            XCTAssertFalse(sentence.isEmpty)
        }
        XCTAssertTrue(GatewayMCPAdminError.notEnrolled.sentence.contains("Approve with this iPhone"))
    }

    func testDeviceKeyStatusReadsEnrolment() async throws {
        let gw = AdminFakeGateway()
        gw.results["_acpcode/device/key"] = .object(["enrolled": .bool(true), "fingerprint": .string("ab")])
        let status = try await GatewayClient(gw).deviceKeyStatus()
        XCTAssertEqual(status, GatewayDeviceKeyStatus(enrolled: true, fingerprint: "ab"))
        gw.results["_acpcode/device/key"] = .object(["enrolled": .bool(false), "device": .string("phone")])
        let named = try await GatewayClient(gw).deviceKeyStatus()
        XCTAssertEqual(named.device, "phone", "the gateway names the device")
    }

    func testTestResultListsToolsOrGivesAFixedFailure() async throws {
        let gw = AdminFakeGateway()
        gw.results["_acpcode/mcp/servers/test"] = .object([
            "ok": .bool(true),
            "tools": .array([.object(["name": .string("search"), "description": .string("Finds things")])])
        ])
        let ok = try await GatewayClient(gw).testMCPServer(id: "aa11bb22cc33dd44ee55ff6677889900")
        XCTAssertEqual(ok.tools, [GatewayMCPTestTool(name: "search", description: "Finds things")])
        XCTAssertNil(ok.failureSentence)

        gw.results["_acpcode/mcp/servers/test"] = .object(["ok": .bool(false), "tools": .array([]), "error": .string("timeout")])
        let failed = try await GatewayClient(gw).testMCPServer(id: "aa11bb22cc33dd44ee55ff6677889900")
        XCTAssertEqual(failed.failureSentence, "The server did not answer in time.")
    }

    func testListDecodesTheAdminFieldsAndIgnoresMissingOnes() throws {
        let full = try JSONDecoder().decode(GatewayMCPServer.self, from: Data("""
        {"id":"aa11bb22cc33dd44ee55ff6677889900","name":"Mail","transport":"stdio","sandbox":"none","headerNames":["X"],
         "envNames":["TOKEN"],"argCount":2,"allowedDomains":["mail.example.com"],"source":"owner","defaultEnabled":true}
        """.utf8))
        XCTAssertTrue(full.runsOutsideSandbox)
        XCTAssertEqual(full.envNames, ["TOKEN"])
        XCTAssertEqual(full.argCount, 2)
        let old = try JSONDecoder().decode(GatewayMCPServer.self, from: Data(#"{"id":"aa11bb22cc33dd44ee55ff6677889900","name":"Old","transport":"http"}"#.utf8))
        XCTAssertNil(old.sandbox)
        XCTAssertFalse(old.runsOutsideSandbox)
        XCTAssertEqual(old.headerNames, [])
    }
}
