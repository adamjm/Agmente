import XCTest
@testable import ACPCode

/// The strict pairing-code parser, version 2 (stage 3 of the simplification plan, FR-104, T-132). Secrets are made
/// at run time and never printed.
final class PairingCodeTests: XCTestCase {
    private let secret = "Ab3_-" + String(repeating: "x", count: 38)

    private func code(u: String = "wss://gateway.example.net:8443", s: String? = nil, n: String? = "Work%20Mac") -> String {
        var text = "acpcode-pair:2?u=" + u + "&s=" + (s ?? secret)
        if let n { text += "&n=" + n }
        return text
    }

    private func parsed(_ text: String) -> PairingCode? {
        if case .success(let code) = PairingCode.parse(text) { return code }
        return nil
    }

    private func refusal(_ text: String) -> PairingCodeError? {
        if case .failure(let error) = PairingCode.parse(text) { return error }
        return nil
    }

    func testAFullCodeGivesTheHostSecretAndName() {
        let result = parsed(code())
        XCTAssertEqual(result?.host, "gateway.example.net:8443")
        XCTAssertEqual(result?.secret, secret)
        XCTAssertEqual(result?.name, "Work Mac")
    }

    func testTheNameIsOptional() {
        let result = parsed(code(n: nil))
        XCTAssertEqual(result?.host, "gateway.example.net:8443")
        XCTAssertNil(result?.name)
    }

    func testAPortIsOptional() {
        XCTAssertEqual(parsed(code(u: "wss://gateway.example.net"))?.host, "gateway.example.net")
    }

    func testAPathThatIsOnlyASlashIsAllowed() {
        XCTAssertEqual(parsed(code(u: "wss://gateway.example.net/"))?.host, "gateway.example.net")
    }

    func testSurroundingWhitespaceIsTrimmed() {
        XCTAssertNotNil(parsed("\n  " + code() + "\n"))
    }

    func testAPercentEncodedNameIsDecodedOnce() {
        // "a%2541b" decodes once to "a%41b". A second decoding would give "aAb".
        XCTAssertEqual(parsed(code(n: "a%2541b"))?.name, "a%41b")
    }

    func testADescriptionNeverShowsTheSecret() {
        guard let result = parsed(code()) else { return XCTFail("code did not parse") }
        XCTAssertFalse(String(describing: result).contains(secret))
        XCTAssertTrue(String(describing: result).contains("gateway.example.net"))
    }

    func testVersionOneIsRefusedWithAskForANewerGateway() {
        XCTAssertEqual(refusal(code().replacingOccurrences(of: ":2?", with: ":1?")), .gatewayTooOld)
        XCTAssertEqual(refusal(code().replacingOccurrences(of: ":2?", with: ":3?")), .unsupportedVersion)
        XCTAssertEqual(refusal(code().replacingOccurrences(of: ":2?", with: ":2x?")), .notPairingCode)
    }

    func testVersionOneUsesItsOwnKeysAndIsNotRead() {
        // A version 1 code with its token in "t" is refused as old, whatever else it holds.
        let old = "acpcode-pair:1?u=wss://gateway.example.net:8443&t=\(secret)&n=Work"
        XCTAssertEqual(refusal(old), .gatewayTooOld)
    }

    func testAnotherSchemeOrTextIsNotACode() {
        XCTAssertEqual(refusal("https://gateway.example.net"), .notPairingCode)
        XCTAssertEqual(refusal("acpcode://session/x/y"), .notPairingCode)
        XCTAssertEqual(refusal("hello"), .notPairingCode)
    }

    func testKeysAreExactAndNoRepeats() {
        XCTAssertEqual(refusal(code() + "&x=1"), .badFields)
        XCTAssertEqual(refusal(code() + "&s=" + secret), .badFields)
        XCTAssertEqual(refusal(code() + "&n=Other"), .badFields)
        XCTAssertEqual(refusal("acpcode-pair:2?u=wss://a.example&s=\(secret)&S=x"), .badFields)
        XCTAssertEqual(refusal("acpcode-pair:2?u=wss://a.example&s=\(secret)&t=\(secret)"), .badFields)
    }

    func testMissingOrEmptyValuesAreRefused() {
        XCTAssertEqual(refusal("acpcode-pair:2?s=\(secret)"), .badFields)
        XCTAssertEqual(refusal("acpcode-pair:2?u=wss://a.example"), .badFields)
        XCTAssertEqual(refusal("acpcode-pair:2?u=&s=\(secret)"), .badFields)
        XCTAssertEqual(refusal("acpcode-pair:2?"), .badFields)
    }

    func testAMalformedPercentEscapeIsRefused() {
        XCTAssertEqual(refusal(code(n: "bad%zz")), .badFields)
        XCTAssertEqual(refusal(code(n: "bad%FF")), .badFields)
    }

    func testOnlyWssAddressesAreAccepted() {
        for address in ["ws://gateway.example.net", "https://gateway.example.net", "WSS://gateway.example.net", "wss:/gateway.example.net", "gateway.example.net"] {
            XCTAssertEqual(refusal(code(u: address)), .badAddress, address)
        }
    }

    func testAnAddressWithAnythingElseIsRefused() {
        for address in [
            "wss://user@gateway.example.net",
            "wss://gateway.example.net/path",
            "wss://gateway.example.net?x=1",
            "wss://gateway.example.net#frag",
            "wss://gateway.example.net:",
            "wss://gateway.example.net:0",
            "wss://gateway.example.net:70000",
            "wss://gateway.example.net:+443",
            "wss://gateway.example.net:44a",
            "wss://",
            "wss://.example.net",
            "wss://bad..example.net",
            "wss://bad_host.example.net",
            "wss://[::1]:8443",
            "wss://gateway example.net",
        ] {
            XCTAssertEqual(refusal(code(u: address)), .badAddress, address)
        }
    }

    func testTheSecretMustHaveTheGatewayFormat() {
        XCTAssertEqual(refusal(code(s: String(repeating: "x", count: 42))), .badSecret)
        XCTAssertEqual(refusal(code(s: String(repeating: "x", count: 44))), .badSecret)
        XCTAssertEqual(refusal(code(s: "+" + String(repeating: "x", count: 42))), .badSecret)
        XCTAssertEqual(refusal(code(s: "=" + String(repeating: "x", count: 42))), .badSecret)
        XCTAssertEqual(refusal(code(s: String(repeating: "é", count: 43))), .badSecret)
    }

    func testTheNameHasLimits() {
        XCTAssertEqual(refusal(code(n: "")), .badFields)
        XCTAssertEqual(refusal(code(n: String(repeating: "a", count: 65))), .badName)
        XCTAssertNotNil(parsed(code(n: String(repeating: "a", count: 64))))
        // 22 two-byte characters are 44 bytes, so they fit; 33 are 66 bytes and do not.
        XCTAssertNotNil(parsed(code(n: String(repeating: "é", count: 22))))
        XCTAssertEqual(refusal(code(n: String(repeating: "é", count: 33))), .badName)
    }

    func testTheNameRefusesControlAndFormatCharacters() {
        XCTAssertEqual(refusal(code(n: "a%0Ab")), .badName)       // line feed
        XCTAssertEqual(refusal(code(n: "a%09b")), .badName)       // tab
        XCTAssertEqual(refusal(code(n: "a%E2%80%AEb")), .badName) // U+202E right-to-left override
        XCTAssertEqual(refusal(code(n: "a%E2%80%A8b")), .badName) // U+2028 line separator
    }

    func testACodeLongerThanTheLimitIsRefusedWhole() {
        let long = code() + "&n=" + String(repeating: "a", count: 2100)
        XCTAssertEqual(refusal(long), .tooLong)
    }

    func testEveryRefusalIsOnePlainSentenceWithoutTheSecret() {
        let errors: [PairingCodeError] = [.tooLong, .notPairingCode, .gatewayTooOld, .unsupportedVersion, .badFields, .badAddress, .badSecret, .badName]
        for error in errors {
            XCTAssertTrue(error.message.hasSuffix("."), error.message)
            XCTAssertFalse(error.message.contains(secret))
            XCTAssertEqual(error.message.filter { $0 == "." }.count, 1, error.message)
        }
    }

    func testAnOldGatewayMessageAsksForAnUpdate() {
        XCTAssertTrue(PairingCodeError.gatewayTooOld.message.contains("update the gateway"))
    }
}
