import Foundation
import Security
import ACPClient

/// Signs one gateway action with this iPhone's device key (D-161). The builder asks it for the import of an agent
/// that brings tools. It is made from one server's connection, so its key and pins are that server's only.
protocol DeviceSigning: Sendable {
    /// `contentSHA256` is the hash the person reviewed. The signature covers it, so it cannot be moved to other content.
    func sign(action: String, contentSHA256: String) async throws -> GatewayDeviceApproval
}

/// The signed action of an import that brings tools (matches the gateway's `agent_import`).
enum BuilderSignedAction {
    static let agentImport = "agent_import"
}

/// Shown when no signer is set up on this iPhone.
enum BuilderSigningText {
    static let notSetUp = "Set up approval with \(DeviceWords.here) first"
}

enum DeviceSigningError: Error, Equatable {
    case notSetUp
}

/// The signer of one server: its device key and its pinned ids, from the same store the MCP screens use. Holds no
/// key itself; each call reads what the server's store has.
struct BuilderDeviceSigner: DeviceSigning {
    let serverId: UUID
    let keys: DeviceKeyStore

    /// True when this iPhone has a key for the server and the server's pins are set.
    var isReady: Bool {
        guard let pins = DeviceApprovalPins.load(serverId: serverId) else { return false }
        return GatewayDeviceSignature.isGatewayID(pins.gatewayID) && GatewayDeviceSignature.isDeviceID(pins.deviceID)
            && ((try? keys.key(serverId: serverId)) ?? nil) != nil
    }

    /// 16 bytes from the system's secure random source, for a single-use nonce.
    static func randomBytes() -> [UInt8] {
        var bytes = [UInt8](repeating: 0, count: 16)
        _ = SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes)
        return bytes
    }

    func sign(action: String, contentSHA256: String) async throws -> GatewayDeviceApproval {
        guard let pins = DeviceApprovalPins.load(serverId: serverId),
              GatewayDeviceSignature.isGatewayID(pins.gatewayID), GatewayDeviceSignature.isDeviceID(pins.deviceID),
              let key = try? keys.key(serverId: serverId),
              let nonce = GatewayDeviceSignature.nonceHex(BuilderDeviceSigner.randomBytes()) else {
            throw DeviceSigningError.notSetUp
        }
        return try await GatewayDeviceSignature.approval(
            action: action, contentSHA256: contentSHA256, gatewayID: pins.gatewayID, device: pins.deviceID,
            nonce: nonce, now: Date(), signer: key
        )
    }
}

/// The server a builder screen works with, taken once when the screen opens. Its client, signer and productivity
/// service all belong to `serverId`, so they never mix two servers.
struct BuilderConnection {
    let serverId: UUID
    let client: GatewayClient
    let keys: DeviceKeyStore
    let productivity: ProductivityService?

    var service: BuilderService { GatewayBuilderService(client: client) }
    var signer: BuilderDeviceSigner { BuilderDeviceSigner(serverId: serverId, keys: keys) }
}
