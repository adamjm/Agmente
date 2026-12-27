import XCTest
import ACPClient
@testable import ACPCode

// The pairing sheet's model, with the socket replaced by a scripted runner (stage 3 of the simplification plan).
// Keys are software keys (Debug builds only); secrets are made at run time.

private final class Flag: @unchecked Sendable {
    var called = false
}

@MainActor
final class PairingFlowModelTests: XCTestCase {
    private let secret = "Ab3_-" + String(repeating: "x", count: 38)
    private let gatewayID = "0123456789abcdef0123456789abcdef"
    private var defaults: UserDefaults!
    private var suiteName = ""

    override func setUp() async throws {
        try await super.setUp()
        suiteName = "PairingFlowModelTests-\(UUID().uuidString)"
        defaults = UserDefaults(suiteName: suiteName)!
    }

    override func tearDown() async throws {
        defaults.removePersistentDomain(forName: suiteName)
        try await super.tearDown()
    }

    private func code(host: String = "gateway.example.net:8443") throws -> PairingCode {
        guard case .success(let code) = PairingCode.parse("acpcode-pair:2?u=wss://\(host)&s=\(secret)&n=Work%20Mac") else {
            throw XCTSkip("fixture did not parse")
        }
        return code
    }

    private var device: GatewayPairedDevice {
        GatewayPairedDevice(token: "paired-token-" + String(repeating: "t", count: 30), device: "work-1a2b", identity: "owner", gatewayId: gatewayID)
    }

    private func server(id: UUID = UUID(), name: String = "Home", host: String = "gateway.example.net:8443") -> ACPServerConfiguration {
        ACPServerConfiguration(id: id, name: name, scheme: "wss", host: host, token: "old-token", cfAccessClientId: "",
                               cfAccessClientSecret: "", workingDirectory: "", serverType: .acp, localOnly: false)
    }

    /// Waits until the model has finished (paired or failed), or gives up after about five seconds.
    private func waitForFinish(_ model: PairingFlowModel) async {
        for _ in 0..<500 {
            switch model.phase {
            case .paired, .failed: return
            default: try? await Task.sleep(for: .milliseconds(10))
            }
        }
    }

    func testANewServerPairsShowsTheDigitsAndSaves() async throws {
        let writer = PairingTestWriter()
        let keys = PairingTestKeys()
        let device = self.device
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { request, _, onWaiting in
            XCTAssertEqual(request.url.absoluteString, "wss://gateway.example.net:8443/pair")
            XCTAssertEqual(request.name.isEmpty, false)
            onWaiting("451904")
            try? await Task.sleep(for: .milliseconds(100))
            return .paired(device)
        }

        model.start()
        await waitForFinish(model)

        XCTAssertEqual(model.phase, .paired(name: "Work Mac"))
        let saved = try XCTUnwrap(model.savedServerId)
        XCTAssertEqual(writer.servers.map(\.id), [saved])
        XCTAssertNotNil(keys.keys[saved], "the phone's key is the saved server's key")
    }

    func testTheDigitsAreShownWhileWaiting() async throws {
        let writer = PairingTestWriter()
        let keys = PairingTestKeys()
        let device = self.device
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, _, onWaiting in
            onWaiting("451904")
            try? await Task.sleep(for: .milliseconds(300))
            return .paired(device)
        }

        model.start()
        for _ in 0..<100 {
            if case .confirm = model.phase { break }
            try await Task.sleep(for: .milliseconds(5))
        }
        XCTAssertEqual(model.phase, .confirm(digits: "451904"))
        await waitForFinish(model)
    }

    func testAFailureSavesNothingAndRemovesTheKey() async throws {
        let writer = PairingTestWriter()
        let keys = PairingTestKeys()
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, _, _ in
            .failed(.used)
        }

        model.start()
        await waitForFinish(model)

        XCTAssertEqual(model.phase, .failed(GatewayPairingFailure.used.message))
        XCTAssertTrue(writer.servers.isEmpty)
        XCTAssertTrue(keys.keys.isEmpty, "the key made for a failed pairing is removed")
        XCTAssertNil(model.savedServerId)
    }

    /// The Mac's check did not match the commitment it sent first: the phone shows no digits, removes the key it made,
    /// and says so in one plain sentence. Nothing is saved.
    func testACommitmentMismatchSavesNothingAndRemovesTheKey() async throws {
        let writer = PairingTestWriter()
        let keys = PairingTestKeys()
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, _, _ in
            .failed(.commitMismatch)
        }

        model.start()
        await waitForFinish(model)

        XCTAssertEqual(model.phase, .failed(GatewayPairingFailure.commitMismatch.message))
        XCTAssertFalse(GatewayPairingFailure.commitMismatch.message.contains("\n"))
        XCTAssertTrue(writer.servers.isEmpty)
        XCTAssertTrue(keys.keys.isEmpty, "the key made for a changed check is removed")
        XCTAssertNil(model.savedServerId)
    }

    /// The gateway accepted the phone, but the phone could not save the server: the person is told, and no key stays.
    func testAPairingThatCannotBeSavedSaysSoAndKeepsNoKey() async throws {
        let writer = PairingTestWriter()
        writer.failAdd = true
        let keys = PairingTestKeys()
        let device = self.device
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, _, _ in
            .paired(device)
        }

        model.start()
        await waitForFinish(model)

        XCTAssertEqual(model.phase, .failed(PairingFlowModel.notSavedMessage))
        XCTAssertTrue(writer.servers.isEmpty)
        XCTAssertTrue(keys.keys.isEmpty)
        XCTAssertNil(model.savedServerId)
    }

    func testAnExistingAddressAsksFirstAndMakesNoKeyBeforeTheAnswer() async throws {
        let existing = server(name: "Home")
        let writer = PairingTestWriter(servers: [existing])
        let keys = PairingTestKeys()
        let ran = Flag()
        let device = self.device
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, _, _ in
            ran.called = true
            return .paired(device)
        }

        XCTAssertEqual(model.target, .existing(existing.id))
        XCTAssertEqual(model.phase, .askReplace(name: "Home"))
        model.start()
        XCTAssertEqual(model.phase, .askReplace(name: "Home"), "start does nothing until the person agrees")
        XCTAssertTrue(keys.keys.isEmpty)
        XCTAssertFalse(ran.called)

        model.confirmReplace()
        await waitForFinish(model)

        XCTAssertEqual(model.phase, .paired(name: "Home"))
        XCTAssertEqual(writer.servers.first?.token, device.token, "the same server now has the new token")
        XCTAssertEqual(writer.servers.first?.id, existing.id)
        XCTAssertNotNil(keys.keys[existing.id])
    }

    func testAPairingFromAServerScreenRefusesAnotherAddress() throws {
        let existing = server(host: "other.example.net:8443")
        let writer = PairingTestWriter(servers: [existing])
        let keys = PairingTestKeys()
        let model = PairingFlowModel(code: try code(), writer: writer, fixedServerId: existing.id, keys: keys, defaults: defaults) { _, _, _ in
            XCTFail("no connection for another address")
            return .failed(.cancelled)
        }

        guard case .failed(let text) = model.phase else { return XCTFail("expected a refusal, got \(model.phase)") }
        XCTAssertTrue(text.contains("another address"))
        model.start()
        XCTAssertTrue(keys.keys.isEmpty)
    }

    // MARK: Cancel and crash

    func testACancelThatComesAfterTheMacSaidYesSavesNothing() async throws {
        let writer = PairingTestWriter()
        let keys = PairingTestKeys()
        let device = self.device
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, _, _ in
            try? await Task.sleep(for: .milliseconds(300))   // ends at once when the task is cancelled
            return .paired(device)
        }

        model.start()
        try await Task.sleep(for: .milliseconds(30))
        model.cancel()
        await waitForFinish(model)

        XCTAssertEqual(model.phase, .failed(GatewayPairingFailure.cancelled.message))
        XCTAssertTrue(writer.servers.isEmpty)
        XCTAssertTrue(keys.keys.isEmpty)
    }

    func testAKeyLeftByAKilledAppIsRemovedAtTheNextStart() async throws {
        let keys = PairingTestKeys()
        let writer = PairingTestWriter()
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, _, _ in
            try? await Task.sleep(for: .seconds(30))        // the app is killed while the digits show
            return .failed(.cancelled)
        }
        model.start()
        try await Task.sleep(for: .milliseconds(30))
        XCTAssertEqual(keys.keys.count, 1)

        PairingFlowModel.removeLeftoverKeys(servers: [], keys: keys, defaults: defaults)

        XCTAssertTrue(keys.keys.isEmpty)
        model.cancel()
    }

    func testTheCleanUpKeepsTheKeyOfASavedServer() async throws {
        let keys = PairingTestKeys()
        let writer = PairingTestWriter()
        let device = self.device
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, _, _ in
            .paired(device)
        }
        // Killed after the server was saved but before the note was cleared: the server's key must stay.
        writer.beforeAdd = { [defaults] id in
            keys.keys[id].map { _ in PairingFlowModel.removeLeftoverKeys(servers: [self.server(id: id)], keys: keys, defaults: defaults!) }
        }
        model.start()
        await waitForFinish(model)

        let saved = try XCTUnwrap(model.savedServerId)
        XCTAssertNotNil(keys.keys[saved])
    }

    // MARK: TLS

    func testALocalOnlyServerIsNotPairedWithAPublicAddress() async throws {
        var existing = server(name: "Home")
        existing.localOnly = true
        let writer = PairingTestWriter(servers: [existing])
        let keys = PairingTestKeys()
        let ran = Flag()
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, _, _ in
            ran.called = true
            return .failed(.cancelled)
        }

        model.confirmReplace()
        await waitForFinish(model)

        XCTAssertFalse(ran.called, "the secret is not sent")
        XCTAssertTrue(keys.keys.isEmpty)
        guard case .failed = model.phase else { return XCTFail("expected a refusal, got \(model.phase)") }
    }

    /// A gateway behind mutual TLS refuses a phone with no certificate, and a new server has none yet.
    func testANewServerCanAddAClientCertificateAndTryAgain() async throws {
        let identity = try ClientIdentityStore.importPKCS12(ClientIdentityStoreTests.testP12, passphrase: "agmente-test")
        let writer = PairingTestWriter()
        let keys = PairingTestKeys()
        let device = self.device
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, tls, _ in
            tls.clientIdentity == nil ? .failed(.unreachable) : .paired(device)
        }

        model.start()
        await waitForFinish(model)
        XCTAssertTrue(model.canAddCertificate)

        model.retry(clientIdentity: identity)
        await waitForFinish(model)

        XCTAssertEqual(model.phase, .paired(name: "Work Mac"))
        XCTAssertNotNil(writer.addedIdentity, "the certificate is saved with the server")
        XCTAssertEqual(keys.keys.count, 1, "the first try's key is gone")
    }

    func testNoCertificateIsOfferedWhereItCannotHelp() async throws {
        for (failure, servers) in [(GatewayPairingFailure.used, []), (.declined, []), (.unreachable, [server()])] {
            let writer = PairingTestWriter(servers: servers)
            let model = PairingFlowModel(code: try code(), writer: writer, keys: PairingTestKeys(), defaults: defaults) { _, _, _ in
                .failed(failure)
            }
            model.start()
            model.confirmReplace()
            await waitForFinish(model)
            XCTAssertFalse(model.canAddCertificate, "\(failure)")
        }
    }

    func testACancelledPairingSavesNothing() async throws {
        let writer = PairingTestWriter()
        let keys = PairingTestKeys()
        let model = PairingFlowModel(code: try code(), writer: writer, keys: keys, defaults: defaults) { _, _, _ in
            .failed(.cancelled)
        }

        model.start()
        await waitForFinish(model)

        XCTAssertEqual(model.phase, .failed(GatewayPairingFailure.cancelled.message))
        XCTAssertTrue(writer.servers.isEmpty)
        XCTAssertTrue(keys.keys.isEmpty)
    }
}
