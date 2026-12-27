import XCTest
import CryptoKit
import ACPClient
@testable import ACPCode

// The phone's approval key (D-161, D-163). The signature is checked with CryptoKit against the public key, over the
// same message the gateway builds (internal/devicekeys, Message). The Secure Enclave is not used in tests.

/// An in-memory key store: one key per server, as the Keychain store keeps.
private final class MemoryDeviceKeyStore: DeviceKeyStore {
    var keys: [UUID: SoftwareDeviceKey] = [:]

    func key(serverId: UUID) throws -> DeviceSigningKey? { keys[serverId] }

    func makeKey(serverId: UUID) throws -> DeviceSigningKey {
        let key = SoftwareDeviceKey()
        keys[serverId] = key
        return key
    }

    func deleteKey(serverId: UUID) throws { keys[serverId] = nil }
    func moveKey(from source: UUID, to target: UUID) throws {
        guard let key = keys[source] else { throw DeviceKeyError.corrupt }
        keys[target] = key
        keys[source] = nil
    }
}

final class DeviceKeyTests: XCTestCase {
    private let gatewayID = "0123456789abcdef0123456789abcdef"
    private let content = "0000000000000000000000000000000000000000000000000000000000000001"
    private let nonce = "00112233445566778899aabbccddeeff"

    func testPublicKeyIsSubjectPublicKeyInfoWithTheFixedHeader() throws {
        let key = SoftwareDeviceKey()
        let der = key.publicKeyDER
        XCTAssertEqual(der.count, 91, "a 26-byte header and a 65-byte point")
        XCTAssertEqual(Array(der.prefix(26)), DeviceKeyFormat.spkiHeader)
        XCTAssertEqual(der[26], 0x04, "uncompressed point")
    }

    func testPEMIsOneBlockThatDecodesToTheSameDER() throws {
        let der = SoftwareDeviceKey().publicKeyDER
        let pem = DeviceKeyFormat.pem(spki: der)
        XCTAssertTrue(pem.hasPrefix("-----BEGIN PUBLIC KEY-----\n"))
        XCTAssertTrue(pem.hasSuffix("-----END PUBLIC KEY-----\n"))
        let body = pem.components(separatedBy: "\n").dropFirst().dropLast(2).joined()
        XCTAssertEqual(Data(base64Encoded: body), der)
        XCTAssertTrue(pem.components(separatedBy: "\n").dropFirst().dropLast(2).allSatisfy { $0.count <= 64 })
    }

    func testFingerprintIsTheSHA256OfTheDER() {
        let der = SoftwareDeviceKey().publicKeyDER
        let expected = SHA256.hash(data: der).map { String(format: "%02x", $0) }.joined()
        XCTAssertEqual(DeviceKeyFormat.fingerprint(spki: der), expected)
        XCTAssertEqual(DeviceKeyFormat.fingerprint(spki: der).count, 64)
    }

    func testSignatureOfTheGatewayMessageVerifiesWithTheDeviceKey() async throws {
        let key = SoftwareDeviceKey()
        let message = try XCTUnwrap(GatewayDeviceSignature.message(gatewayID: gatewayID, action: "mcp_server_put",
                                                                    contentSHA256: content, device: "phone", nonce: nonce,
                                                                    expires: 1_800_000_120))
        let der = try await key.sign(message)
        XCTAssertTrue((68...72).contains(der.count), "DER, not the raw r and s form")
        let signature = try P256.Signing.ECDSASignature(derRepresentation: der)
        let publicKey = try P256.Signing.PublicKey(derRepresentation: key.publicKeyDER)
        XCTAssertTrue(publicKey.isValidSignature(signature, for: message))

        var changed = message
        changed.append(0x31)
        XCTAssertFalse(publicKey.isValidSignature(signature, for: changed), "any change to the message is refused")
    }

    func testTheSignedMessageIsTheGoldenStringFromTheGatewayTests() throws {
        let message = try XCTUnwrap(GatewayDeviceSignature.message(gatewayID: gatewayID, action: "step_install",
                                                                    contentSHA256: content, device: "phone", nonce: nonce,
                                                                    expires: 1_800_000_120))
        XCTAssertEqual(String(decoding: message, as: UTF8.self),
                       "acpcode-step-sig-v1\n\(gatewayID)\nstep_install\n\(content)\nphone\n\(nonce)\n1800000120")
    }

    func testKeysAreKeptPerServer() throws {
        let store = MemoryDeviceKeyStore()
        let a = UUID()
        let b = UUID()
        let keyA = try store.makeKey(serverId: a)
        _ = try store.makeKey(serverId: b)
        XCTAssertEqual(try store.key(serverId: a)?.publicKeyDER, keyA.publicKeyDER)
        XCTAssertNotEqual(try store.key(serverId: b)?.publicKeyDER, keyA.publicKeyDER)
    }

    func testMakingAKeyReplacesTheOldOne() throws {
        let store = MemoryDeviceKeyStore()
        let id = UUID()
        let first = try store.makeKey(serverId: id).publicKeyDER
        let second = try store.makeKey(serverId: id).publicKeyDER
        XCTAssertNotEqual(first, second, "the earlier key cannot approve any more")
        try store.deleteKey(serverId: id)
        XCTAssertNil(try store.key(serverId: id))
    }

    func testPinsAreKeptPerServerInDefaults() throws {
        let suite = try XCTUnwrap(UserDefaults(suiteName: "DeviceKeyTests.pins"))
        defer { suite.removePersistentDomain(forName: "DeviceKeyTests.pins") }
        let id = UUID()
        XCTAssertNil(DeviceApprovalPins.load(serverId: id, defaults: suite))
        DeviceApprovalPins(gatewayID: gatewayID, deviceID: "phone").save(serverId: id, defaults: suite)
        XCTAssertEqual(DeviceApprovalPins.load(serverId: id, defaults: suite),
                       DeviceApprovalPins(gatewayID: gatewayID, deviceID: "phone"))
        XCTAssertNil(DeviceApprovalPins.load(serverId: UUID(), defaults: suite))
    }

    // The gateway id is pasted from the Mac: spaces and upper case are accepted, and it is saved in lower case.
    func testGatewayIDIsCleanedBeforeItIsSaved() {
        XCTAssertEqual(DeviceApprovalPins.normalizedGatewayID("  0123456789ABCDEF0123456789abcdef \n"), gatewayID)
    }

    // The device id the gateway reports replaces the typed one, and a malformed report is ignored.
    func testReportedDeviceIDWinsAndAMalformedOneIsIgnored() throws {
        let suite = try XCTUnwrap(UserDefaults(suiteName: "DeviceKeyTests.reported"))
        defer { suite.removePersistentDomain(forName: "DeviceKeyTests.reported") }
        let id = UUID()
        DeviceApprovalPins(gatewayID: gatewayID, deviceID: "typed").save(serverId: id, defaults: suite)
        XCTAssertEqual(DeviceApprovalPins.load(serverId: id, defaults: suite)?.deviceID, "typed")
        DeviceApprovalPins.adoptReportedDevice("phone-1", serverId: id, defaults: suite)
        XCTAssertEqual(DeviceApprovalPins.load(serverId: id, defaults: suite)?.deviceID, "phone-1")
        DeviceApprovalPins.adoptReportedDevice("bad id\n", serverId: id, defaults: suite)
        XCTAssertEqual(DeviceApprovalPins.reportedDevice(serverId: id, defaults: suite), "phone-1")
    }

    #if DEBUG && targetEnvironment(simulator)
    // The simulator path stores a software key in the Keychain. It proves the round trip, not the Secure Enclave.
    func testKeychainStoreReadsBackTheSameKey() throws {
        let store = KeychainDeviceKeyStore(service: "com.acpcode.devicekey.tests")
        let id = UUID()
        defer { try? store.deleteKey(serverId: id) }
        let made = try store.makeKey(serverId: id)
        XCTAssertEqual(try store.key(serverId: id)?.publicKeyDER, made.publicKeyDER)
        try store.deleteKey(serverId: id)
        XCTAssertNil(try store.key(serverId: id))
    }
    #endif
}
