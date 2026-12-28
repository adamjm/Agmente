import XCTest
@testable import ACPCode
import ACPClient

/// The pairing flow outside the scanner and its sheets: the advanced group, the link refusal and the app's own URL
/// settings (stage 3 of the simplification plan, FR-104, T-132). Matching an address and saving are in
/// PairingSaveTests; the sheet's phases are in PairingFlowModelTests.
final class PairingFlowTests: XCTestCase {
    private let secret = "Ab3_-" + String(repeating: "x", count: 38)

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
        let link = URL(string: "acpcode-pair:2?u=wss://gateway.example.net:8443&s=\(secret)&n=Work")!
        XCTAssertTrue(DeepLink.isPairingCodeLink(link))
        XCTAssertNil(DeepLink.parse(link))
        let old = URL(string: "acpcode-pair:1?u=wss://gateway.example.net:8443&t=\(secret)&n=Work")!
        XCTAssertTrue(DeepLink.isPairingCodeLink(old), "a version 1 link is refused the same way")
        XCTAssertNil(DeepLink.parse(old))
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
