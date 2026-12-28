import Foundation
import Security
import ACPClient

// The gateway's MCP server list as the phone manages it (D-163, FR-94 to FR-96). The model reads the list, reports
// the device's key state, and signs and sends each change. It holds no secret: a form's values go to the editor,
// which clears them after a save (`MCPServerEditorModel`).

/// Where this device stands for approving changes on one gateway.
enum DeviceApprovalState: Equatable {
    /// Not read yet.
    case unknown
    /// No key was made on this iPhone.
    case noKey
    /// A key was made, but the gateway does not have it yet.
    case notEnrolled
    /// The gateway has a key for this device, and it is the one on this iPhone.
    case enrolled(fingerprint: String)
    /// The gateway has a key for this device, but this iPhone's key is a different one. Make a key and enrol it.
    case keyMismatch
    /// The gateway could not be asked.
    case unreachable(String)
}

/// Sends the admin calls. It only uses the pinned ids of a server and the key of that server.
@MainActor
final class GatewayMCPAdminModel: ObservableObject {
    enum Phase: Equatable {
        case loading
        case loaded
        case failed(String)
    }

    @Published private(set) var servers: [GatewayMCPServer] = []
    @Published private(set) var phase: Phase = .loading
    @Published private(set) var approval: DeviceApprovalState = .unknown
    /// A short line after a change or a refusal, in plain words.
    @Published var notice: String?

    let serverId: UUID
    private let clientProvider: () -> GatewayClient?
    private let keys: DeviceKeyStore
    private let defaults: UserDefaults
    private let now: () -> Date
    private let randomBytes: () -> [UInt8]

    init(serverId: UUID,
         clientProvider: @escaping () -> GatewayClient?,
         keys: DeviceKeyStore = KeychainDeviceKeyStore(),
         defaults: UserDefaults = .standard,
         now: @escaping () -> Date = Date.init,
         randomBytes: @escaping () -> [UInt8] = GatewayMCPAdminModel.secureRandomBytes) {
        self.serverId = serverId
        self.clientProvider = clientProvider
        self.keys = keys
        self.defaults = defaults
        self.now = now
        self.randomBytes = randomBytes
    }

    /// The gateway client, for the views that open the enrolment screen.
    var client: GatewayClient? { clientProvider() }

    /// True when this device has a key the gateway holds and the gateway's id is saved here, so a change can be signed.
    var canSign: Bool {
        if case .enrolled = approval { return pins != nil }
        return false
    }

    /// The ids the person pinned for this server, or nil until the device is set up.
    var pins: DeviceApprovalPins? { DeviceApprovalPins.load(serverId: serverId, defaults: defaults) }

    /// The gateway's servers, as the phone may see them.
    func reload() async {
        guard let client = clientProvider() else {
            phase = .failed("Not connected to the gateway.")
            return
        }
        if phase != .loaded { phase = .loading } // a refresh keeps the rows, and the screen opened from one
        do {
            servers = try await client.mcpServers()
            phase = .loaded
        } catch {
            phase = .failed(GatewayMCPAdminError.sentence(for: error))
        }
    }

    /// Reads the device's enrolment from the gateway and compares it with the key on this iPhone.
    func refreshApproval() async {
        let local = try? keys.key(serverId: serverId)
        guard let client = clientProvider() else {
            approval = .unreachable("Not connected to the gateway.")
            return
        }
        do {
            let status = try await client.deviceKeyStatus()
            DeviceApprovalPins.adoptReportedDevice(status.device, serverId: serverId, defaults: defaults)
            approval = Self.approvalState(local: local.map { DeviceKeyFormat.fingerprint(spki: $0.publicKeyDER) },
                                          gateway: status)
        } catch {
            approval = .unreachable(GatewayMCPAdminError.sentence(for: error))
        }
    }

    /// The state from the two fingerprints. Pure, so it is tested without a gateway.
    static func approvalState(local: String?, gateway: GatewayDeviceKeyStatus) -> DeviceApprovalState {
        guard let local else { return gateway.enrolled ? .keyMismatch : .noKey }
        guard gateway.enrolled else { return .notEnrolled }
        guard let remote = gateway.fingerprint, remote == local else { return .keyMismatch }
        return .enrolled(fingerprint: local)
    }

    /// Makes this device's key for the server. Any earlier key stops working for approvals.
    func makeKey() throws -> DeviceSigningKey {
        let key = try keys.makeKey(serverId: serverId)
        approval = .notEnrolled
        return key
    }

    /// Signs and sends a put. Throws `GatewayMCPAdminError` with a sentence the screens show.
    /// Returns the stored id. The text is signed exactly as it is sent.
    func save(_ draft: GatewayMCPEntryDraft) async throws -> String {
        let (client, text, pins, key) = try prepareSigned(draft.entryText())
        let id = try await client.putMCPServer(entryText: text, gatewayID: pins.gatewayID, device: pins.deviceID,
                                               nonce: try nonce(), now: now(), signer: key)
        await reloadQuietly()
        return id
    }

    /// Signs and sends a delete of one server.
    func delete(id: String) async throws {
        let (client, _, pins, key) = try prepareSigned(id)
        try await client.deleteMCPServer(id: id, gatewayID: pins.gatewayID, device: pins.deviceID,
                                         nonce: try nonce(), now: now(), signer: key)
        await reloadQuietly()
    }

    /// Signs the use of one server for tasks or calendar, over the exact mapping text the owner was shown, and sends it
    /// (simplify-build-plan 6). `serverId` is the gateway's MCP server id. Throws as the other signed calls do; a
    /// `changed` refusal means the proposal is no longer the one on the gateway, and the caller proposes again.
    func useForAgenda(serverId: String, kind: GatewaySourceKind, proposal: GatewaySourceProposal) async throws {
        let (client, _, pins, key) = try prepareSigned(proposal.mappingText)
        try await client.setSource(serverId: serverId, kind: kind, proposal: proposal, gatewayID: pins.gatewayID,
                                   device: pins.deviceID, nonce: try nonce(), now: now(), signer: key)
    }

    /// Asks the gateway to start one server and list its tools. Nothing is signed.
    func test(id: String) async throws -> GatewayMCPTestResult {
        guard let client = clientProvider() else { throw GatewayMCPAdminError.disconnected }
        return try await client.testMCPServer(id: id)
    }

    // MARK: - Helpers

    /// What a signed call needs: the client, the text, the pins and the key. Each refusal is a sentence.
    private func prepareSigned(_ text: String) throws -> (GatewayClient, String, DeviceApprovalPins, DeviceSigningKey) {
        guard let client = clientProvider() else { throw GatewayMCPAdminError.disconnected }
        guard let pins else { throw GatewayMCPAdminError.refused(code: -32001, message: "", reason: "not_enrolled") }
        guard GatewayDeviceSignature.isGatewayID(pins.gatewayID), GatewayDeviceSignature.isDeviceID(pins.deviceID) else {
            throw GatewayMCPAdminError.refused(code: -32001, message: "", reason: "not_enrolled")
        }
        guard let key = try? keys.key(serverId: serverId) else {
            throw GatewayMCPAdminError.refused(code: -32001, message: "", reason: "not_enrolled")
        }
        return (client, text, pins, key)
    }

    private func nonce() throws -> String {
        guard let value = GatewayDeviceSignature.nonceHex(randomBytes()) else { throw GatewayMCPAdminError.invalidResponse }
        return value
    }

    private func reloadQuietly() async {
        await reload()
    }

    static func secureRandomBytes() -> [UInt8] {
        var bytes = [UInt8](repeating: 0, count: 16)
        _ = SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes)
        return bytes
    }
}

extension GatewayMCPAdminError {
    /// The sentence for any error a call throws. Admin errors keep their reason; anything else is a plain line.
    static func sentence(for error: Error) -> String {
        if let admin = error as? GatewayMCPAdminError { return admin.sentence }
        if let gateway = error as? GatewayError { return gateway.message }
        if let key = error as? DeviceKeyError, key == .signFailed { return "Not approved. Nothing was changed." }
        return "Could not reach the gateway. Try again."
    }
}
