import Foundation
import CryptoKit
import Security
import ACPClient

// The phone's signing key for changes to the gateway's MCP list (D-161, D-163, FR-94 to FR-96). One key per
// gateway server entry. On a device the key lives in the Secure Enclave, is never exportable, and each use asks
// for Face ID or the passcode (user presence). The private key never leaves the chip; the Keychain keeps only
// the Secure Enclave's own handle, which is useless on another device.
//
// A software key stands in on the simulator, where there is no Secure Enclave. It exists only in Debug builds.

/// A key that signs approvals. The signature is DER (what the gateway checks).
protocol DeviceSigningKey: GatewayDeviceSigning {
    /// The public key as SubjectPublicKeyInfo DER: 91 bytes for P-256.
    var publicKeyDER: Data { get }
}

/// One key per gateway server. Tests use an in-memory store; the app uses `KeychainDeviceKeyStore`.
protocol DeviceKeyStore: AnyObject {
    /// The key of a server, or nil when none was made.
    func key(serverId: UUID) throws -> DeviceSigningKey?
    /// Makes a key for a server, replacing any earlier one. The old key cannot sign again.
    func makeKey(serverId: UUID) throws -> DeviceSigningKey
    /// Removes a server's key. A missing key is not an error.
    func deleteKey(serverId: UUID) throws
    /// Gives `target` the key that `source` holds, replacing the key `target` had, and removes `source`. A pairing
    /// uses this last, after the server is saved, so a failure before it leaves the old key in place. A missing
    /// source key is an error, and nothing changes.
    func moveKey(from source: UUID, to target: UUID) throws
}

enum DeviceKeyError: Error, Equatable {
    /// This device cannot make a Secure Enclave key (for example, no passcode is set).
    case unavailable
    /// Signing failed or was cancelled at the Face ID or passcode prompt.
    case signFailed
    /// The stored key could not be read back.
    case corrupt
}

/// The fixed prefix of a P-256 SubjectPublicKeyInfo, in front of the 65-byte uncompressed point. The gateway
/// reads the same bytes (internal/devicekeys).
enum DeviceKeyFormat {
    static let spkiHeader: [UInt8] = [
        0x30, 0x59, 0x30, 0x13, 0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x02, 0x01,
        0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00
    ]

    /// The PEM text the Mac enrols (`enrol-device` reads it from standard input).
    static func pem(spki: Data) -> String {
        let body = spki.base64EncodedString()
        var lines: [String] = []
        var rest = Substring(body)
        while !rest.isEmpty {
            lines.append(String(rest.prefix(64)))
            rest = rest.dropFirst(64)
        }
        return "-----BEGIN PUBLIC KEY-----\n" + lines.joined(separator: "\n") + "\n-----END PUBLIC KEY-----\n"
    }

    /// SHA-256 of the key's DER, in lowercase hex. The gateway reports the same value for an enrolled key.
    static func fingerprint(spki: Data) -> String {
        SHA256.hash(data: spki).map { String(format: "%02x", $0) }.joined()
    }
}

#if DEBUG
/// The software key, for the simulator and for tests. Debug builds only; release code never reaches it.
final class SoftwareDeviceKey: DeviceSigningKey, @unchecked Sendable {
    private let key: P256.Signing.PrivateKey

    init(key: P256.Signing.PrivateKey = P256.Signing.PrivateKey()) {
        self.key = key
    }

    var publicKeyDER: Data { key.publicKey.derRepresentation }

    /// The raw key, for the Keychain on the simulator.
    var rawRepresentation: Data { key.rawRepresentation }

    func sign(_ message: Data) async throws -> Data {
        try key.signature(for: message).derRepresentation
    }
}
#endif

/// The Secure Enclave key. Signing shows the Face ID or passcode prompt.
final class SecureEnclaveDeviceKey: DeviceSigningKey, @unchecked Sendable {
    private let key: SecureEnclave.P256.Signing.PrivateKey

    init(key: SecureEnclave.P256.Signing.PrivateKey) {
        self.key = key
    }

    var publicKeyDER: Data { key.publicKey.derRepresentation }

    /// The handle that the Keychain keeps. It names this key on this device only.
    var dataRepresentation: Data { key.dataRepresentation }

    func sign(_ message: Data) async throws -> Data {
        do {
            return try key.signature(for: message).derRepresentation
        } catch {
            throw DeviceKeyError.signFailed
        }
    }

    /// A new key with user presence required for each use and no export.
    static func make() throws -> SecureEnclaveDeviceKey {
        var error: Unmanaged<CFError>?
        guard let access = SecAccessControlCreateWithFlags(
            nil, kSecAttrAccessibleWhenUnlockedThisDeviceOnly, [.privateKeyUsage, .userPresence], &error
        ) else {
            throw DeviceKeyError.unavailable
        }
        do {
            return SecureEnclaveDeviceKey(key: try SecureEnclave.P256.Signing.PrivateKey(accessControl: access))
        } catch {
            throw DeviceKeyError.unavailable
        }
    }
}

/// The Keychain-backed store. A device key's handle is kept per server, in a generic-password item that cannot
/// sync and is readable only while the device is unlocked.
final class KeychainDeviceKeyStore: DeviceKeyStore {
    private let service: String

    init(service: String = "com.acpcode.devicekey") {
        self.service = service
    }

    func key(serverId: UUID) throws -> DeviceSigningKey? {
        guard let data = try read(serverId: serverId) else { return nil }
        #if DEBUG && targetEnvironment(simulator)
        if let software = try? P256.Signing.PrivateKey(rawRepresentation: data) {
            return SoftwareDeviceKey(key: software)
        }
        #endif
        guard let key = try? SecureEnclave.P256.Signing.PrivateKey(dataRepresentation: data) else {
            throw DeviceKeyError.corrupt
        }
        return SecureEnclaveDeviceKey(key: key)
    }

    func makeKey(serverId: UUID) throws -> DeviceSigningKey {
        try deleteKey(serverId: serverId)
        #if DEBUG && targetEnvironment(simulator)
        let software = SoftwareDeviceKey()
        try write(software.rawRepresentation, serverId: serverId)
        return software
        #else
        let key = try SecureEnclaveDeviceKey.make()
        try write(key.dataRepresentation, serverId: serverId)
        return key
        #endif
    }

    func deleteKey(serverId: UUID) throws {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: serverId.uuidString
        ]
        let status = SecItemDelete(query as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else { throw DeviceKeyError.unavailable }
    }

    func moveKey(from source: UUID, to target: UUID) throws {
        guard let data = try read(serverId: source) else { throw DeviceKeyError.corrupt }
        // The target's item is updated in place, so the old key is replaced in one step, never removed first.
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: target.uuidString
        ]
        let status = SecItemUpdate(query as CFDictionary, [kSecValueData as String: data] as CFDictionary)
        if status == errSecItemNotFound {
            try write(data, serverId: target)
        } else if status != errSecSuccess {
            throw DeviceKeyError.unavailable
        }
        // The target has the key now. A source left behind holds a key nothing uses, so a failure here is not
        // reported: reporting it would undo a pairing that has already worked.
        try? deleteKey(serverId: source)
    }

    private func read(serverId: UUID) throws -> Data? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: serverId.uuidString,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne
        ]
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = item as? Data else { throw DeviceKeyError.corrupt }
        return data
    }

    private func write(_ data: Data, serverId: UUID) throws {
        let attributes: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: serverId.uuidString,
            kSecAttrAccessible as String: kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
            kSecAttrSynchronizable as String: false,
            kSecValueData as String: data
        ]
        guard SecItemAdd(attributes as CFDictionary, nil) == errSecSuccess else { throw DeviceKeyError.unavailable }
    }
}

/// The ids a gateway server needs before a change can be signed. A pairing saves both as the Mac sent them on the
/// pairing connection (the gateway id is the one its first commitment was made over). Without a pairing, the gateway
/// id is typed (or pasted) from the `enrol-device` output, and the device id is the one the gateway reports for this
/// device in `_acpcode/device/key`; the person types it only for a gateway that does not report it. Neither is
/// secret. Kept in UserDefaults, one entry per server id.
struct DeviceApprovalPins: Equatable {
    var gatewayID: String
    var deviceID: String

    /// The gateway id as the gateway prints it: lower case, no spaces around it. Text copied with it, such as
    /// the whole line or the whole output of `enrol-device`, is left out when it holds exactly one gateway id.
    static func normalizedGatewayID(_ text: String) -> String {
        let clean = text.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let ids = Set(clean.split { !($0.isLetter || $0.isNumber) }.map(String.init).filter(GatewayDeviceSignature.isGatewayID))
        return ids.count == 1 ? ids.first ?? clean : clean
    }

    private static func key(_ serverId: UUID) -> String { "acpcode.devicePins.\(serverId.uuidString)" }
    private static func reportedKey(_ serverId: UUID) -> String { "acpcode.deviceReported.\(serverId.uuidString)" }

    static func load(serverId: UUID, defaults: UserDefaults = .standard) -> DeviceApprovalPins? {
        guard let dict = defaults.dictionary(forKey: key(serverId)) as? [String: String],
              let gateway = dict["gatewayID"] else { return nil }
        guard let device = reportedDevice(serverId: serverId, defaults: defaults) ?? dict["deviceID"], !device.isEmpty else {
            return nil
        }
        return DeviceApprovalPins(gatewayID: gateway, deviceID: device)
    }

    func save(serverId: UUID, defaults: UserDefaults = .standard) {
        defaults.set(["gatewayID": Self.normalizedGatewayID(gatewayID), "deviceID": deviceID], forKey: Self.key(serverId))
    }

    /// The device id the gateway reported for this device, if one was reported and is well formed.
    static func reportedDevice(serverId: UUID, defaults: UserDefaults = .standard) -> String? {
        defaults.string(forKey: reportedKey(serverId)).flatMap { GatewayDeviceSignature.isDeviceID($0) ? $0 : nil }
    }

    /// Keeps the device id the gateway reported. A malformed value is ignored.
    static func adoptReportedDevice(_ device: String?, serverId: UUID, defaults: UserDefaults = .standard) {
        guard let device, GatewayDeviceSignature.isDeviceID(device) else { return }
        defaults.set(device, forKey: reportedKey(serverId))
    }

    static func remove(serverId: UUID, defaults: UserDefaults = .standard) {
        defaults.removeObject(forKey: key(serverId))
        defaults.removeObject(forKey: reportedKey(serverId))
    }
}
