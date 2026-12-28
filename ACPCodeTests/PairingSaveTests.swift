import XCTest
import ACPClient
import Security
@testable import ACPCode

// The save of a pairing, all or nothing (stage 3 of the simplification plan, D-177). The fakes below are also used by
// PairingFlowModelTests. Keys are software keys (Debug builds only); secrets are made at run time.

/// An in-memory key store. `failMove` makes `moveKey` fail before it changes anything, as a Keychain error would.
final class PairingTestKeys: DeviceKeyStore {
    var keys: [UUID: SoftwareDeviceKey] = [:]
    var failMove = false

    func key(serverId: UUID) throws -> DeviceSigningKey? { keys[serverId] }

    func makeKey(serverId: UUID) throws -> DeviceSigningKey {
        let key = SoftwareDeviceKey()
        keys[serverId] = key
        return key
    }

    func deleteKey(serverId: UUID) throws { keys[serverId] = nil }

    func moveKey(from source: UUID, to target: UUID) throws {
        guard !failMove else { throw DeviceKeyError.unavailable }
        guard let key = keys[source] else { throw DeviceKeyError.corrupt }
        keys[target] = key
        keys[source] = nil
    }
}

struct PairingTestFailure: Error {}

/// A server writer that keeps the servers in memory. Each `fail…` flag makes that step throw before it changes anything.
@MainActor
final class PairingTestWriter: PairingServerWriter {
    var servers: [ACPServerConfiguration]
    var failAdd = false
    var failUpdate = false
    private(set) var restored: [UUID] = []
    /// What the last `addPairedServer` was given, and whether `beforeAdd` found the rest of the set in place.
    private(set) var addedIdentity: SecIdentity?
    var beforeAdd: ((UUID) -> Void)?

    init(servers: [ACPServerConfiguration] = []) {
        self.servers = servers
    }

    func addPairedServer(id: UUID, name: String, host: String, token: String, clientIdentity: SecIdentity?) throws {
        if failAdd { throw PairingTestFailure() }
        beforeAdd?(id)
        addedIdentity = clientIdentity
        servers.append(ACPServerConfiguration(id: id, name: name, scheme: "wss", host: host, token: token,
                                              cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "",
                                              serverType: .acp, localOnly: false))
    }

    func updatePairedServer(_ original: ACPServerConfiguration, token: String) throws {
        if failUpdate { throw PairingTestFailure() }
        guard let index = servers.firstIndex(where: { $0.id == original.id }) else { throw PairingTestFailure() }
        servers[index].scheme = "wss"
        servers[index].token = token
    }

    func restorePairedServer(_ original: ACPServerConfiguration) throws {
        restored.append(original.id)
        guard let index = servers.firstIndex(where: { $0.id == original.id }) else { return }
        servers[index] = original
    }
}

@MainActor
final class PairingSaveTests: XCTestCase {
    private let gatewayID = "0123456789abcdef0123456789abcdef"
    private let otherGatewayID = "fedcba9876543210fedcba9876543210"
    private var defaults: UserDefaults!
    private var suiteName = ""

    override func setUp() async throws {
        try await super.setUp()
        suiteName = "PairingSaveTests-\(UUID().uuidString)"
        defaults = UserDefaults(suiteName: suiteName)!
    }

    override func tearDown() async throws {
        defaults.removePersistentDomain(forName: suiteName)
        try await super.tearDown()
    }

    private func paired(gateway: String? = nil) -> GatewayPairedDevice {
        GatewayPairedDevice(token: "paired-token-" + String(repeating: "t", count: 30), device: "work-1a2b", identity: "owner",
                            gatewayId: gateway ?? gatewayID)
    }

    private func existing(id: UUID = UUID(), host: String = "gateway.example.net:8443") -> ACPServerConfiguration {
        ACPServerConfiguration(id: id, name: "Home", scheme: "ws", host: host, token: "old-token",
                               cfAccessClientId: "cf-id", cfAccessClientSecret: "cf-secret", workingDirectory: "/Work",
                               serverType: .acp, localOnly: true)
    }

    private func save(keyId: UUID, target: PairingTarget, writer: PairingServerWriter, keys: DeviceKeyStore) -> PairingSave {
        PairingSave(writer: writer, keys: keys, defaults: defaults, keyId: keyId, target: target,
                    name: "Work Mac", host: "gateway.example.net:8443")
    }

    // MARK: Matching an address

    func testAnAddressMatchesIgnoringCaseAndATrailingSlash() {
        let id = UUID()
        let servers = [existing(id: id, host: "Gateway.Example.net:8443/")]
        XCTAssertEqual(PairingTarget.matching(host: "gateway.example.net:8443", in: servers), .existing(id))
    }

    /// The app's own writer: a certificate the Keychain refuses must leave no server, key or pins behind, and the
    /// caller is told (simplify 7a).
    func testACertificateThatCannotBeSavedUndoesThePairing() throws {
        let identity = try ClientIdentityStore.importPKCS12(ClientIdentityStoreTests.testP12, passphrase: "agmente-test")
        let storage = SessionStorage.inMemory()
        var saveAttempts = 0
        let app = AppViewModel(storage: storage, defaults: defaults, shouldStartNetworkMonitoring: false,
                               shouldConnectOnStartup: false,
                               saveClientIdentity: { _, _ in saveAttempts += 1; throw PairingTestFailure() })
        let keys = PairingTestKeys()
        let keyId = UUID()
        _ = try keys.makeKey(serverId: keyId)
        var pairing = save(keyId: keyId, target: .newServer, writer: app, keys: keys)
        pairing.clientIdentity = identity

        XCTAssertThrowsError(try pairing.commit(paired()))

        XCTAssertEqual(saveAttempts, 1)
        XCTAssertTrue(app.servers.isEmpty)
        XCTAssertTrue(storage.fetchServers().isEmpty)
        XCTAssertNil(keys.keys[keyId])
        XCTAssertNil(DeviceApprovalPins.load(serverId: keyId, defaults: defaults))
    }

    /// The by-hand form says the server was not saved instead of listing one that cannot connect.
    func testAServerWhoseCertificateCannotBeSavedIsNotAdded() throws {
        let identity = try ClientIdentityStore.importPKCS12(ClientIdentityStoreTests.testP12, passphrase: "agmente-test")
        let storage = SessionStorage.inMemory()
        let app = AppViewModel(storage: storage, defaults: defaults, shouldStartNetworkMonitoring: false,
                               shouldConnectOnStartup: false,
                               saveClientIdentity: { _, _ in throw PairingTestFailure() })

        XCTAssertFalse(app.addServer(name: "By hand", scheme: "wss", host: "gateway.example.net", token: "t",
                                     cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: "",
                                     clientIdentity: identity))
        XCTAssertTrue(app.servers.isEmpty)
        XCTAssertTrue(storage.fetchServers().isEmpty)
    }

    /// An edit whose new certificate the Keychain refuses changes nothing and says so (simplify 7a).
    func testAnEditWhoseCertificateCannotBeSavedChangesNothing() throws {
        let identity = try ClientIdentityStore.importPKCS12(ClientIdentityStoreTests.testP12, passphrase: "agmente-test")
        let storage = SessionStorage.inMemory()
        let app = AppViewModel(storage: storage, defaults: defaults, shouldStartNetworkMonitoring: false,
                               shouldConnectOnStartup: false,
                               saveClientIdentity: { _, _ in throw PairingTestFailure() })
        XCTAssertTrue(app.addServer(name: "Mac", scheme: "wss", host: "gateway.example.net", token: "t",
                                    cfAccessClientId: "", cfAccessClientSecret: "", workingDirectory: ""))
        let id = try XCTUnwrap(app.servers.first?.id)

        let message = app.updateServer(id, with: ValidatedServerConfiguration(
            name: "Mac", scheme: "wss", host: "other.example.net", token: "t", cfAccessClientId: "",
            cfAccessClientSecret: "", workingDirectory: "", serverType: .acp, agentInfo: nil, localOnly: false,
            spkiPins: "", clientIdentity: identity, clientIdentityChanged: true))

        XCTAssertEqual(message, AppViewModel.certificateNotSavedOnEditText)
        XCTAssertEqual(app.servers.first?.host, "gateway.example.net", "the edit is not half applied")
        XCTAssertEqual(storage.fetchServers().first?.host, "gateway.example.net")
    }

    func testADifferentPortIsADifferentServer() {
        let servers = [existing(host: "gateway.example.net")]
        XCTAssertEqual(PairingTarget.matching(host: "gateway.example.net:8443", in: servers), .newServer)
    }

    // MARK: New server

    func testANewServerIsSavedWithItsKeyAndPins() throws {
        let writer = PairingTestWriter()
        let keys = PairingTestKeys()
        let keyId = UUID()
        _ = try keys.makeKey(serverId: keyId)

        let serverId = try save(keyId: keyId, target: .newServer, writer: writer, keys: keys).commit(paired())

        XCTAssertEqual(serverId, keyId, "a new server takes the key's id")
        XCTAssertEqual(writer.servers.map(\.id), [keyId])
        XCTAssertEqual(writer.servers.first?.token, paired().token)
        XCTAssertEqual(writer.servers.first?.scheme, "wss")
        XCTAssertNotNil(keys.keys[keyId], "the key stays with its server")
        XCTAssertEqual(DeviceApprovalPins.load(serverId: keyId, defaults: defaults), DeviceApprovalPins(gatewayID: gatewayID, deviceID: "work-1a2b"))
    }

    func testANewServerThatFailsToAddLeavesNothing() throws {
        let writer = PairingTestWriter()
        writer.failAdd = true
        let keys = PairingTestKeys()
        let keyId = UUID()
        _ = try keys.makeKey(serverId: keyId)

        XCTAssertThrowsError(try save(keyId: keyId, target: .newServer, writer: writer, keys: keys).commit(paired()))

        XCTAssertTrue(writer.servers.isEmpty)
        XCTAssertNil(keys.keys[keyId], "the new key is removed")
        XCTAssertNil(DeviceApprovalPins.load(serverId: keyId, defaults: defaults))
    }

    /// A crash between two steps must not leave a server without its key and pins: the server is added last.
    func testANewServerAppearsOnlyAfterItsKeyAndPinsAreSaved() throws {
        let writer = PairingTestWriter()
        let keys = PairingTestKeys()
        let keyId = UUID()
        _ = try keys.makeKey(serverId: keyId)
        var complete = false
        writer.beforeAdd = { [defaults] id in
            complete = keys.keys[id] != nil && DeviceApprovalPins.load(serverId: id, defaults: defaults!) != nil
        }

        _ = try save(keyId: keyId, target: .newServer, writer: writer, keys: keys).commit(paired())

        XCTAssertTrue(complete)
    }

    // MARK: Existing server

    func testAnExistingServerKeepsTheAddressAsItWasTyped() throws {
        let id = UUID()
        let writer = PairingTestWriter(servers: [existing(id: id, host: "Gateway.Example.net:8443/")])
        let keys = PairingTestKeys()
        let keyId = UUID()
        _ = try keys.makeKey(serverId: keyId)

        _ = try save(keyId: keyId, target: .existing(id), writer: writer, keys: keys).commit(paired())

        XCTAssertEqual(writer.servers.first?.host, "Gateway.Example.net:8443/", "the same address is not a new address")
    }

    func testAnExistingServerKeepsItsSettingsAndGetsTheNewKeyLast() throws {
        let id = UUID()
        let original = existing(id: id)
        let writer = PairingTestWriter(servers: [original])
        let keys = PairingTestKeys()
        let keyId = UUID()
        let oldKey = try keys.makeKey(serverId: id)
        _ = try keys.makeKey(serverId: keyId)

        let saved = try save(keyId: keyId, target: .existing(id), writer: writer, keys: keys).commit(paired())

        XCTAssertEqual(saved, id)
        let updated = try XCTUnwrap(writer.servers.first)
        XCTAssertEqual(updated.token, paired().token)
        XCTAssertEqual(updated.scheme, "wss")
        XCTAssertEqual(updated.name, "Home", "the name stays")
        XCTAssertEqual(updated.cfAccessClientId, "cf-id", "the other settings stay")
        XCTAssertTrue(updated.localOnly, "the local-only setting stays")
        XCTAssertNotEqual(keys.keys[id]?.publicKeyDER, oldKey.publicKeyDER, "the server has the new key")
        XCTAssertNil(keys.keys[keyId], "the temporary key is gone")
        XCTAssertEqual(DeviceApprovalPins.load(serverId: id, defaults: defaults)?.gatewayID, gatewayID)
    }

    func testAFailedKeyMoveRestoresTheServerAndKeepsTheOldKey() throws {
        let id = UUID()
        let original = existing(id: id)
        let writer = PairingTestWriter(servers: [original])
        let keys = PairingTestKeys()
        let keyId = UUID()
        let oldKey = try keys.makeKey(serverId: id)
        _ = try keys.makeKey(serverId: keyId)
        keys.failMove = true
        // The server already had pins from an earlier pairing; they must come back as they were.
        DeviceApprovalPins(gatewayID: otherGatewayID, deviceID: "old-device").save(serverId: id, defaults: defaults)

        XCTAssertThrowsError(try save(keyId: keyId, target: .existing(id), writer: writer, keys: keys).commit(paired()))

        XCTAssertEqual(writer.restored, [id])
        XCTAssertEqual(writer.servers.first, original, "the server is as it was")
        XCTAssertEqual(keys.keys[id]?.publicKeyDER, oldKey.publicKeyDER, "the old key still signs")
        XCTAssertNil(keys.keys[keyId], "the temporary key is removed")
        XCTAssertEqual(DeviceApprovalPins.load(serverId: id, defaults: defaults), DeviceApprovalPins(gatewayID: otherGatewayID, deviceID: "old-device"))
    }

    func testAFailedUpdateChangesNothing() throws {
        let id = UUID()
        let original = existing(id: id)
        let writer = PairingTestWriter(servers: [original])
        writer.failUpdate = true
        let keys = PairingTestKeys()
        let keyId = UUID()
        _ = try keys.makeKey(serverId: keyId)

        XCTAssertThrowsError(try save(keyId: keyId, target: .existing(id), writer: writer, keys: keys).commit(paired()))

        XCTAssertEqual(writer.servers, [original])
        XCTAssertNil(keys.keys[keyId])
        XCTAssertNil(keys.keys[id], "the server had no key here, and none is made")
    }

    func testAServerThatIsGoneIsAnErrorAndNothingIsKept() throws {
        let writer = PairingTestWriter()
        let keys = PairingTestKeys()
        let keyId = UUID()
        _ = try keys.makeKey(serverId: keyId)

        XCTAssertThrowsError(try save(keyId: keyId, target: .existing(UUID()), writer: writer, keys: keys).commit(paired())) { error in
            XCTAssertEqual(error as? PairingSaveError, .serverGone)
        }
        XCTAssertNil(keys.keys[keyId])
    }
}
