import XCTest
import ACP
import ACPClient
@testable import ACPCode

// "Approve with this iPhone": pasting the gateway id must be enough, and the screen must say what happened.

private final class EnrolGateway: GatewayCalling, @unchecked Sendable {
    var answer: ACP.Value = .null
    var error: Error?
    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        if let error { throw error }
        return answer
    }
}

private final class EnrolKeys: DeviceKeyStore {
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

@MainActor
final class DeviceEnrolmentModelTests: XCTestCase {
    private let gatewayID = "0123456789abcdef0123456789abcdef"
    private let fingerprint = String(repeating: "ab", count: 32)
    private let server = UUID()
    private var defaults: UserDefaults!
    private let keys = EnrolKeys()
    private let gateway = EnrolGateway()

    override func setUp() async throws {
        let name = "DeviceEnrolmentModelTests"
        defaults = UserDefaults(suiteName: name)!
        defaults.removePersistentDomain(forName: name)
    }

    private func model() -> DeviceEnrolmentModel {
        DeviceEnrolmentModel(serverId: server, keys: keys, defaults: defaults)
    }

    private func saved() -> DeviceApprovalPins? { DeviceApprovalPins.load(serverId: server, defaults: defaults) }

    private func enrolled(_ key: DeviceSigningKey) -> ACP.Value {
        .object(["enrolled": .bool(true), "device": .string("iphone"),
                 "fingerprint": .string(DeviceKeyFormat.fingerprint(spki: key.publicKeyDER))])
    }

    /// Pairing from this screen saves a new key and new ids. The screen must show those, and must not write the
    /// ids it read earlier back over them.
    func testAfterPairingFromThisScreenTheOldIDsDoNotComeBack() async throws {
        let old = DeviceApprovalPins(gatewayID: String(repeating: "c", count: 32), deviceID: "iphone")
        old.save(serverId: server, defaults: defaults)
        let model = model()

        _ = try keys.makeKey(serverId: server)
        DeviceApprovalPins(gatewayID: gatewayID, deviceID: "iphone").save(serverId: server, defaults: defaults)
        DeviceApprovalPins.adoptReportedDevice("iphone", serverId: server, defaults: defaults)
        model.reload()
        gateway.answer = enrolled(try XCTUnwrap(try keys.key(serverId: server)))
        await model.refresh(client: GatewayClient(gateway))

        XCTAssertEqual(saved()?.gatewayID, gatewayID)
        XCTAssertEqual(model.gatewayID, gatewayID)
        XCTAssertNotNil(model.publicPEM, "the screen does not offer to make another key")
        XCTAssertTrue(model.isDone)
    }

    func testPastingTheIDSavesItAndSaysDone() async throws {
        gateway.answer = enrolled(try keys.makeKey(serverId: server))
        let model = model()
        await model.refresh(client: GatewayClient(gateway))
        XCTAssertFalse(model.isDone)
        model.pasteGatewayID(" \(gatewayID.uppercased())\n")
        XCTAssertEqual(saved(), DeviceApprovalPins(gatewayID: gatewayID, deviceID: "iphone"))
        XCTAssertTrue(model.isDone)
        XCTAssertEqual(model.idsResult?.hasPrefix("Done."), true)
    }

    func testAnIDTypedOrPastedInTheFieldIsSavedToo() async throws {
        gateway.answer = enrolled(try keys.makeKey(serverId: server))
        let model = model()
        await model.refresh(client: GatewayClient(gateway))
        model.gatewayID = String(gatewayID.dropLast())
        model.gatewayIDChanged()
        XCTAssertNil(saved(), "an unfinished id is not saved")
        model.gatewayID = gatewayID
        model.gatewayIDChanged()
        XCTAssertEqual(saved()?.gatewayID, gatewayID)
    }

    func testTheWholeOutputOfTheCommandCanBePasted() async throws {
        gateway.answer = enrolled(try keys.makeKey(serverId: server))
        let model = model()
        await model.refresh(client: GatewayClient(gateway))
        model.pasteGatewayID("""
        Enrolled a signing key for device "iphone". Fingerprint (SHA-256 of the key): \(fingerprint)
        Gateway id (part of every signed message): \(gatewayID)
        """)
        XCTAssertEqual(saved()?.gatewayID, gatewayID)
        XCTAssertEqual(model.gatewayID, gatewayID)
    }

    /// The gateway finds its own config file, so the person fills in nothing.
    func testTheEnrolCommandHasNothingLeftToFillIn() async throws {
        gateway.answer = enrolled(try keys.makeKey(serverId: server))
        let model = model()
        await model.refresh(client: GatewayClient(gateway))
        XCTAssertEqual(model.enrolCommand, "acpcode-gateway enrol-device iphone")
    }

    func testTextWithTwoIDsIsNotGuessed() {
        let two = "\(gatewayID) \(String(repeating: "f", count: 32))"
        XCTAssertFalse(GatewayDeviceSignature.isGatewayID(DeviceApprovalPins.normalizedGatewayID(two)))
    }

    func testTheFingerprintIsNamedAsTheWrongValue() {
        let model = model()
        model.pasteGatewayID(fingerprint)
        XCTAssertEqual(model.idsProblem?.contains("fingerprint"), true)
        XCTAssertNil(saved())
    }

    func testAnEmptyClipboardSaysSoNextToTheField() {
        let model = model()
        model.pasteGatewayID(nil)
        XCTAssertEqual(model.idsMessage?.hasPrefix("Nothing to paste"), true)
    }

    func testAnIDPastedBeforeTheGatewayAnswersIsSavedWhenItDoes() async throws {
        gateway.answer = enrolled(try keys.makeKey(serverId: server))
        let model = model()
        model.pasteGatewayID(gatewayID)
        XCTAssertNil(saved())
        XCTAssertNotNil(model.idsResult, "the screen says what is missing")
        await model.refresh(client: GatewayClient(gateway))
        XCTAssertEqual(saved()?.deviceID, "iphone")
        XCTAssertTrue(model.isDone)
    }

    func testAKeyTheGatewayDoesNotHaveYetIsNotCalledDone() async throws {
        let key = try keys.makeKey(serverId: server)
        gateway.answer = .object(["enrolled": .bool(false), "device": .string("iphone")])
        let model = model()
        await model.refresh(client: GatewayClient(gateway))
        model.pasteGatewayID(gatewayID)
        XCTAssertFalse(model.isDone)
        XCTAssertEqual(model.idsResult?.contains("step 2"), true)
        gateway.answer = enrolled(key)
        await model.refresh(client: GatewayClient(gateway))
        XCTAssertTrue(model.isDone, "the next look at the gateway finishes it")
    }

    func testATypedDeviceIDNeedsTheButton() {
        let model = model()
        model.typedDeviceID = "ip"
        model.gatewayID = gatewayID
        model.gatewayIDChanged()
        XCTAssertNil(saved())
        model.typedDeviceID = "iphone"
        model.saveIDs()
        XCTAssertEqual(saved()?.deviceID, "iphone")
        XCTAssertTrue(model.idsAreSaved)
    }
}
