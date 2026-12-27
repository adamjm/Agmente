import ACPClient
import Foundation

// Saving a pairing all or nothing (stage 3 of the simplification plan, D-177). A paired gateway's server, token,
// pinned gateway id, device id and approval key are one set. Each step records how to undo itself. If a later step
// fails, the undo steps run in reverse, the pairing's key is removed, and the caller gets an error. A new server is
// saved last, so it never appears without its key and pins. An existing server's key is moved last, so the old key
// stays in place until everything else has worked.

/// The servers part of a pairing. `AppViewModel` conforms (AppViewModel+Pairing.swift); tests use a fake that can
/// fail a step on purpose.
@MainActor
protocol PairingServerWriter: AnyObject {
    /// The saved servers, in the order the app lists them.
    var servers: [ACPServerConfiguration] { get }
    /// Adds a server with a given id, a wss address and a token. It is the server the pairing key belongs to.
    func addPairedServer(id: UUID, name: String, host: String, token: String, clientIdentity: SecIdentity?) throws
    /// Gives an existing server a new token and `wss`, keeping its address, name and other settings.
    func updatePairedServer(_ original: ACPServerConfiguration, token: String) throws
    /// Puts back a server as it was before `updatePairedServer`.
    func restorePairedServer(_ original: ACPServerConfiguration) throws
}

/// Which server a pairing ends in. A code for an address that already has a server asks first, then replaces that
/// server; otherwise a new server is added.
enum PairingTarget: Equatable {
    case newServer
    case existing(UUID)

    /// The server with the same address, if there is one. Two addresses name one server when they match ignoring case
    /// and a trailing slash.
    static func matching(host: String, in servers: [ACPServerConfiguration]) -> PairingTarget {
        guard let match = servers.first(where: { sameAddress($0.host, host) }) else { return .newServer }
        return .existing(match.id)
    }

    static func sameAddress(_ a: String, _ b: String) -> Bool {
        normalizedAddress(a) == normalizedAddress(b)
    }

    private static func normalizedAddress(_ value: String) -> String {
        var text = value.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        while text.hasSuffix("/") { text.removeLast() }
        return text
    }
}

enum PairingSaveError: Error, Equatable {
    /// The server a pairing was for is no longer saved.
    case serverGone
}

/// One pairing's save. `keyId` is the id the key was made under: the new server's id, or a temporary id that
/// `moveKey` moves to an existing server.
@MainActor
struct PairingSave {
    let writer: PairingServerWriter
    let keys: DeviceKeyStore
    let defaults: UserDefaults
    let keyId: UUID
    let target: PairingTarget
    let name: String
    /// The address of a new server. An existing one keeps the address as the person typed it.
    let host: String
    /// The certificate added for a new server, if the gateway asks for one.
    var clientIdentity: SecIdentity?

    /// Saves the paired gateway. Returns the id of the server it ends in. On any failure nothing from this pairing
    /// is left, and the key made for it is removed.
    func commit(_ paired: GatewayPairedDevice) throws -> UUID {
        var undo: [() -> Void] = []
        func savePins(_ serverId: UUID) {
            let before = DeviceApprovalPins.load(serverId: serverId, defaults: defaults)
            let beforeReported = DeviceApprovalPins.reportedDevice(serverId: serverId, defaults: defaults)
            DeviceApprovalPins(gatewayID: paired.gatewayId, deviceID: paired.device).save(serverId: serverId, defaults: defaults)
            DeviceApprovalPins.adoptReportedDevice(paired.device, serverId: serverId, defaults: defaults)
            undo.append { [defaults] in
                // Clear both entries first: the reported device id wins over the saved one when read, so one
                // left from this pairing would hide the restored value.
                DeviceApprovalPins.remove(serverId: serverId, defaults: defaults)
                before?.save(serverId: serverId, defaults: defaults)
                DeviceApprovalPins.adoptReportedDevice(beforeReported, serverId: serverId, defaults: defaults)
            }
        }
        do {
            switch target {
            case .newServer:
                savePins(keyId)
                try writer.addPairedServer(id: keyId, name: name, host: host, token: paired.token, clientIdentity: clientIdentity)
                return keyId
            case .existing(let id):
                guard let original = writer.servers.first(where: { $0.id == id }) else { throw PairingSaveError.serverGone }
                try writer.updatePairedServer(original, token: paired.token)
                undo.append { [writer] in try? writer.restorePairedServer(original) }
                savePins(id)
                // The key goes last. It replaces that server's key in one step.
                try keys.moveKey(from: keyId, to: id)
                return id
            }
        } catch {
            for step in undo.reversed() { step() }
            try? keys.deleteKey(serverId: keyId)
            throw error
        }
    }
}
