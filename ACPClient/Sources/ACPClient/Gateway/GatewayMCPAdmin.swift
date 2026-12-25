import Foundation
import CryptoKit
import ACP

// The phone's changes to the gateway's MCP server list and the device key that signs them (D-163, FR-94 to
// FR-96, goals build plan section 5). The signed text, the hash and the message are built here so the app and
// the tests share one implementation. The gateway checks the same message (internal/devicekeys).

/// A refusal of an admin call, with the gateway's `data.reason` when it sent one. `sentence` is the plain text
/// the screens show, so every reason the gateway can send has a sentence.
public enum GatewayMCPAdminError: Error, Equatable, Sendable {
    /// The phone's device has no enrolled key on the gateway. Enrolment happens on the Mac.
    case notEnrolled
    /// The change was refused. `reason` is the fixed word from the gateway, if it sent one.
    case refused(code: Int, message: String, reason: String?)
    /// The connection is closed.
    case disconnected
    /// The answer was not in the documented shape.
    case invalidResponse

    /// The plain sentence for a person. Never a value, a command or a header name.
    public var sentence: String {
        switch self {
        case .notEnrolled:
            return GatewayMCPAdminCopy.notEnrolled
        case .disconnected:
            return "Not connected to the gateway."
        case .invalidResponse:
            return "The gateway sent an answer this app does not understand."
        case .refused(_, let message, let reason):
            switch reason {
            case "signature_required", "not_enrolled": return GatewayMCPAdminCopy.notEnrolled
            case "signature_expired": return "The approval expired. Try again."
            case "signature_invalid": return "The approval did not match this change. Try again."
            case "nonce_reused": return "This approval was already used. Try again."
            case "host_only": return "This server runs outside the sandbox and is set up on the gateway host."
            case "secrets_needed": return "The address, program, arguments or variables changed, so enter every secret again."
            case "secret_missing": return "A header or variable has no value, and none is stored. Add its value."
            case "unknown_id": return "This server was removed on the gateway. Refresh the list."
            case "busy": return "Another test is running. Try again in a moment."
            case "agent_tool": return "This tool came with an agent. Change it in the Agents project and import it again."
            default: return message.isEmpty ? "The gateway refused this change." : message
            }
        }
    }
}

public enum GatewayMCPAdminCopy {
    public static let notEnrolled = "This iPhone cannot approve changes yet. Set it up under Approve with this iPhone in Settings."
}

/// The signing rules of a device approval (internal/devicekeys). Pure.
public enum GatewayDeviceSignature {
    /// Separates these signatures from any other use of the device key.
    public static let domain = "acpcode-step-sig-v1"
    /// How long an approval lasts, in seconds (the gateway allows up to 600).
    public static let lifetimeSeconds = 120
    /// The action names of the two signed methods.
    public static let actionPut = "mcp_server_put"
    public static let actionDelete = "mcp_server_delete"

    /// SHA-256 of the exact text, in lowercase hex. The gateway hashes the same bytes.
    public static func contentHash(_ text: String) -> String {
        SHA256.hash(data: Data(text.utf8)).map { String(format: "%02x", $0) }.joined()
    }

    /// The bytes that are signed, or nil when a field is outside its form (the gateway refuses those too).
    public static func message(gatewayID: String, action: String, contentSHA256: String, device: String, nonce: String, expires: Int) -> Data? {
        guard isHex(gatewayID, count: 32), isAction(action), isHex(contentSHA256, count: 64),
              isDevice(device), isHex(nonce, count: 32) else { return nil }
        let fields = [domain, gatewayID, action, contentSHA256, device, nonce, String(expires)]
        return Data(fields.joined(separator: "\n").utf8)
    }

    /// A gateway id as the gateway prints it: 32 lowercase hex digits.
    public static func isGatewayID(_ text: String) -> Bool { isHex(text, count: 32) }

    /// A device id as `new-token` makes it: 1 to 64 letters, digits, dots, dashes or underscores.
    public static func isDeviceID(_ text: String) -> Bool { isDevice(text) }

    /// Sixteen random bytes as 32 lowercase hex digits. `bytes` must hold 16 bytes.
    public static func nonceHex(_ bytes: [UInt8]) -> String? {
        guard bytes.count == 16 else { return nil }
        return bytes.map { String(format: "%02x", $0) }.joined()
    }

    private static func isHex(_ text: String, count: Int) -> Bool {
        text.utf8.count == count && text.utf8.allSatisfy { ($0 >= 48 && $0 <= 57) || ($0 >= 97 && $0 <= 102) }
    }

    private static func isAction(_ text: String) -> Bool {
        guard let first = text.unicodeScalars.first, first.value >= 97, first.value <= 122, text.count <= 64 else { return false }
        return text.unicodeScalars.allSatisfy { ($0.value >= 97 && $0.value <= 122) || ($0.value >= 48 && $0.value <= 57) || $0 == "_" }
    }

    private static func isDevice(_ text: String) -> Bool {
        guard !text.isEmpty, text.utf8.count <= 64 else { return false }
        return text.unicodeScalars.allSatisfy { s in
            (s.value >= 65 && s.value <= 90) || (s.value >= 97 && s.value <= 122) || (s.value >= 48 && s.value <= 57) || s == "." || s == "_" || s == "-"
        }
    }
}

/// Signs an approval message with the device key. The app implements it with the Secure Enclave key; tests use
/// a software key. Returns the DER signature (ECDSA P-256, SHA-256 over the message).
public protocol GatewayDeviceSigning: Sendable {
    func sign(_ message: Data) async throws -> Data
}

/// One `signature` object of a signed call. `sig` is the DER signature in base64.
public struct GatewayDeviceApproval: Equatable, Sendable {
    public let nonce: String
    public let expires: Int
    public let sig: String

    public var acpValue: ACP.Value {
        .object(["nonce": .string(nonce), "expires": .int(expires), "sig": .string(sig)])
    }
}

/// A pair in a header or environment list. A nil value keeps the stored value of that name (an existing server).
public struct GatewayMCPPair: Equatable, Sendable {
    public var name: String
    public var value: String?

    public init(name: String, value: String?) {
        self.name = name
        self.value = value
    }
}

/// An entry as the editor sends it. Nil lists keep the stored lists of an existing server (the gateway's rule).
public struct GatewayMCPEntryDraft: Equatable, Sendable {
    public var id: String?
    public var name: String
    /// `http` or `stdio`.
    public var transport: String
    public var url: String?
    public var command: String?
    public var args: [String]?
    public var headers: [GatewayMCPPair]?
    public var env: [GatewayMCPPair]?
    public var defaultEnabled: Bool
    public var allowedDomains: [String]
    public var signInHelp: String?

    public init(id: String? = nil, name: String, transport: String, url: String? = nil, command: String? = nil,
                args: [String]? = nil, headers: [GatewayMCPPair]? = nil, env: [GatewayMCPPair]? = nil,
                defaultEnabled: Bool = true, allowedDomains: [String] = [], signInHelp: String? = nil) {
        self.id = id
        self.name = name
        self.transport = transport
        self.url = url
        self.command = command
        self.args = args
        self.headers = headers
        self.env = env
        self.defaultEnabled = defaultEnabled
        self.allowedDomains = allowedDomains
        self.signInHelp = signInHelp
    }

    /// The exact JSON text that is signed and sent as `entry`. Keys are sorted, so the same draft always gives
    /// the same text. Only the fields of the gateway's entry are written (the gateway refuses any other).
    public func entryText() -> String {
        var object: [String: Any] = [
            "name": name,
            "transport": transport,
            "defaultEnabled": defaultEnabled,
            "allowedDomains": allowedDomains,
            "sandbox": "srt"
        ]
        if let id, !id.isEmpty { object["id"] = id }
        if let url { object["url"] = url }
        if let command { object["command"] = command }
        if let signInHelp, !signInHelp.isEmpty { object["signInHelp"] = signInHelp }
        if let args { object["args"] = args }
        if let headers { object["headers"] = headers.map(Self.pairObject) }
        if let env { object["env"] = env.map(Self.pairObject) }
        let data = (try? JSONSerialization.data(withJSONObject: object, options: [.sortedKeys, .withoutEscapingSlashes])) ?? Data("{}".utf8)
        return String(decoding: data, as: UTF8.self)
    }

    private static func pairObject(_ pair: GatewayMCPPair) -> [String: Any] {
        var object: [String: Any] = ["name": pair.name]
        if let value = pair.value { object["value"] = value }
        return object
    }
}

/// The device key state as the gateway reports it for this device.
public struct GatewayDeviceKeyStatus: Equatable, Sendable {
    public let enrolled: Bool
    /// SHA-256 of the enrolled key's DER, in hex, when enrolled.
    public let fingerprint: String?
    /// The token's own id for this device, which `enrol-device` takes. Nil from a gateway that does not send it.
    public let device: String?

    public init(enrolled: Bool, fingerprint: String?, device: String? = nil) {
        self.enrolled = enrolled
        self.fingerprint = fingerprint
        self.device = device
    }
}

/// One tool a test found.
public struct GatewayMCPTestTool: Equatable, Sendable, Identifiable {
    public let name: String
    public let description: String
    public var id: String { name }

    public init(name: String, description: String) {
        self.name = name
        self.description = description
    }
}

/// The answer of `_acpcode/mcp/servers/test`. `error` is one of the gateway's fixed words.
public struct GatewayMCPTestResult: Equatable, Sendable {
    public let ok: Bool
    public let tools: [GatewayMCPTestTool]
    public let error: String?

    /// The plain sentence for a failed test.
    public var failureSentence: String? {
        guard !ok else { return nil }
        switch error {
        case "timeout": return "The server did not answer in time."
        case "unreachable": return "The server could not be reached."
        case "start_failed": return "The server could not be started."
        case "bad_reply": return "The server sent an answer the gateway does not understand."
        case "busy": return "Another test is running. Try again in a moment."
        default: return "The server did not pass the test."
        }
    }
}

public extension GatewayClient {
    /// `_acpcode/device/key`: whether this device has an enrolled key, and its fingerprint.
    func deviceKeyStatus() async throws -> GatewayDeviceKeyStatus {
        let result = try await adminCall("_acpcode/device/key", .object([:]))
        guard let enrolled = result["enrolled"]?.boolValue else { throw GatewayMCPAdminError.invalidResponse }
        return GatewayDeviceKeyStatus(enrolled: enrolled, fingerprint: result["fingerprint"]?.stringValue,
                                      device: result["device"]?.stringValue)
    }

    /// Signs `text` as the gateway will check it, then sends `_acpcode/mcp/servers/put {entry, signature}`.
    /// The signature covers the exact `text`. Returns the stored id.
    func putMCPServer(entryText text: String, gatewayID: String, device: String, nonce: String, now: Date,
                      signer: GatewayDeviceSigning) async throws -> String {
        let approval = try await approve(action: GatewayDeviceSignature.actionPut, contentText: text,
                                         gatewayID: gatewayID, device: device, nonce: nonce, now: now, signer: signer)
        let result = try await adminCall("_acpcode/mcp/servers/put", .object([
            "entry": .string(text),
            "signature": approval.acpValue
        ]))
        guard let id = result["id"]?.stringValue else { throw GatewayMCPAdminError.invalidResponse }
        return id
    }

    /// Signs the id and sends `_acpcode/mcp/servers/delete {id, signature}`.
    func deleteMCPServer(id: String, gatewayID: String, device: String, nonce: String, now: Date,
                         signer: GatewayDeviceSigning) async throws {
        let approval = try await approve(action: GatewayDeviceSignature.actionDelete, contentText: id,
                                         gatewayID: gatewayID, device: device, nonce: nonce, now: now, signer: signer)
        _ = try await adminCall("_acpcode/mcp/servers/delete", .object([
            "id": .string(id),
            "signature": approval.acpValue
        ]))
    }

    /// `_acpcode/mcp/servers/test {id}`: initialize and list the tools of one server. Not signed.
    func testMCPServer(id: String) async throws -> GatewayMCPTestResult {
        let result = try await adminCall("_acpcode/mcp/servers/test", .object(["id": .string(id)]))
        guard let ok = result["ok"]?.boolValue else { throw GatewayMCPAdminError.invalidResponse }
        let tools = (result["tools"]?.arrayValue ?? []).compactMap { item -> GatewayMCPTestTool? in
            guard let name = item["name"]?.stringValue, !name.isEmpty else { return nil }
            return GatewayMCPTestTool(name: name, description: item["description"]?.stringValue ?? "")
        }
        return GatewayMCPTestResult(ok: ok, tools: tools, error: result["error"]?.stringValue)
    }

    /// Builds the signed approval for one content text. The message is checked before anything is sent.
    internal func approve(action: String, contentText: String, gatewayID: String, device: String, nonce: String,
                          now: Date, signer: GatewayDeviceSigning) async throws -> GatewayDeviceApproval {
        let expires = Int(now.timeIntervalSince1970) + GatewayDeviceSignature.lifetimeSeconds
        let hash = GatewayDeviceSignature.contentHash(contentText)
        guard let message = GatewayDeviceSignature.message(gatewayID: gatewayID, action: action, contentSHA256: hash,
                                                           device: device, nonce: nonce, expires: expires) else {
            throw GatewayMCPAdminError.refused(code: -32602, message: "The approval is not in the expected form.", reason: "signature_invalid")
        }
        let der = try await signer.sign(message)
        return GatewayDeviceApproval(nonce: nonce, expires: expires, sig: der.base64EncodedString())
    }

    /// One call of the admin methods. A JSON-RPC refusal keeps its code, message and `data.reason`.
    internal func adminCall(_ method: String, _ params: ACP.Value) async throws -> ACP.Value {
        do {
            return try await caller.gatewayCall(method: method, params: params)
        } catch let error as ACPServiceError {
            switch error {
            case .rpc(_, let rpc):
                throw GatewayMCPAdminError.refused(code: rpc.code, message: rpc.message, reason: nil)
            case .rpcData(_, let rpc, let data):
                throw GatewayMCPAdminError.refused(code: rpc.code, message: rpc.message, reason: data["reason"]?.stringValue)
            case .disconnected:
                throw GatewayMCPAdminError.disconnected
            case .unsupportedMessage:
                throw GatewayMCPAdminError.invalidResponse
            }
        } catch GatewayError.disconnected {
            throw GatewayMCPAdminError.disconnected
        }
    }
}
