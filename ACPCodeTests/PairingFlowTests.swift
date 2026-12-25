import XCTest
@testable import ACPCode
import ACPClient

/// The pairing flow outside the scanner: the form plan, the link refusal and the app's own URL settings
/// (PLAN 27.1, FR-104, T-132).
final class PairingFlowTests: XCTestCase {
    private let token = "Ab3_-" + String(repeating: "x", count: 38)

    private func code(host: String = "gateway.example.net:8443", name: String? = "Work Mac") throws -> PairingCode {
        var text = "acpcode-pair:1?u=wss://\(host)&t=\(token)"
        if let name { text += "&n=\(name.replacingOccurrences(of: " ", with: "%20"))" }
        guard case .success(let code) = PairingCode.parse(text) else { throw XCTSkip("fixture did not parse") }
        return code
    }

    private func server(id: UUID = UUID(), name: String, host: String, scheme: String = "wss") -> ACPServerConfiguration {
        ACPServerConfiguration(id: id, name: name, scheme: scheme, host: host, token: "old", cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "", serverType: .acp, localOnly: false)
    }

    func testANewAddressFillsTheFormFromTheCode() throws {
        let plan = PairingFormPlan.make(try code(), existing: [])
        XCTAssertEqual(plan.name, "Work Mac")
        XCTAssertEqual(plan.host, "gateway.example.net:8443")
        XCTAssertEqual(plan.token, token)
        XCTAssertEqual(plan.scheme, "wss")
        XCTAssertFalse(plan.localOnly)
        XCTAssertNil(plan.existingServerId)
    }

    func testTheNameFallsBackToTheAddressWhenTheCodeHasNone() throws {
        XCTAssertEqual(PairingFormPlan.make(try code(name: nil), existing: []).name, "gateway.example.net:8443")
    }

    func testASameAddressServerIsFoundIgnoringCaseAndATrailingSlash() throws {
        let id = UUID()
        let existing = [server(id: id, name: "Home", host: "Gateway.Example.net:8443/")]
        let plan = PairingFormPlan.make(try code(), existing: existing)
        XCTAssertEqual(plan.existingServerId, id)
    }

    func testADifferentPortIsADifferentServer() throws {
        let existing = [server(name: "Home", host: "gateway.example.net")]
        XCTAssertNil(PairingFormPlan.make(try code(), existing: existing).existingServerId)
    }

    func testAPlainWsServerAtTheSameAddressIsStillTheSameServer() throws {
        let id = UUID()
        let existing = [server(id: id, name: "LAN", host: "gateway.example.net:8443", scheme: "ws")]
        XCTAssertEqual(PairingFormPlan.make(try code(), existing: existing).existingServerId, id)
    }

    func testTheAdvancedGroupOpensOnlyForAValueInIt() {
        func has(scheme: String = "wss", localOnly: Bool = false, pins: String = "", identity: Bool = false,
                 workingDirectory: String = "", cfId: String = "", cfSecret: String = "", type: ServerType = .acp) -> Bool {
            AddServerAdvancedRules.hasValue(scheme: scheme, localOnly: localOnly, spkiPins: pins, hasClientIdentity: identity,
                                            workingDirectory: workingDirectory, cfAccessClientId: cfId,
                                            cfAccessClientSecret: cfSecret, serverType: type)
        }
        XCTAssertFalse(has())
        XCTAssertFalse(has(pins: "   "), "blank pins are not a value")
        XCTAssertTrue(has(scheme: "ws"))
        XCTAssertTrue(has(localOnly: true))
        XCTAssertTrue(has(pins: "AAAA"))
        XCTAssertTrue(has(identity: true))
        XCTAssertTrue(has(workingDirectory: "/Users/me/Work"))
        XCTAssertTrue(has(cfId: "id"))
        XCTAssertTrue(has(cfSecret: "secret"))
        XCTAssertTrue(has(type: .codexAppServer))
    }

    func testAPairingLinkIsNeverAServerOrASession() throws {
        let link = URL(string: "acpcode-pair:1?u=wss://gateway.example.net:8443&t=\(token)&n=Work")!
        XCTAssertTrue(DeepLink.isPairingCodeLink(link))
        XCTAssertNil(DeepLink.parse(link))
        XCTAssertFalse(DeepLink.isPairingCodeLink(URL(string: "acpcode://session/2F0C6E4A-1B7D-4C8E-9A55-0123456789AB/abc")!))
    }

    func testTheAppDoesNotRegisterThePairingScheme() {
        let types = Bundle.main.object(forInfoDictionaryKey: "CFBundleURLTypes") as? [[String: Any]] ?? []
        let schemes = types.flatMap { ($0["CFBundleURLSchemes"] as? [String]) ?? [] }.map { $0.lowercased() }
        XCTAssertFalse(schemes.contains(PairingCode.scheme))
        XCTAssertTrue(schemes.contains("acpcode"))
    }

    func testTheCameraHasAPlainUsageSentence() {
        let text = Bundle.main.object(forInfoDictionaryKey: "NSCameraUsageDescription") as? String ?? ""
        XCTAssertFalse(text.isEmpty)
        XCTAssertTrue(text.hasSuffix("."))
    }
}
