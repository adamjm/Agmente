import ACPCodeTransport
import CryptoKit
import Foundation

// The phone's side of pairing (stage 3 of the simplification plan, D-177). The phone opens `wss://<address>/pair`
// with the one-time secret from the code as its Bearer token. The Mac first says `hello` with a commitment to a
// nonce and the gateway id. Only after that does the phone send its offer with its new public key. The Mac then
// answers with a `check` that reveals the nonce and the gateway id. The phone checks them against the commitment,
// and both screens show the same six digits. The Mac answers `paired` (the token, device id and identity) only
// after the person types yes on the Mac.
//
// This file holds the pure parts: the digits, the messages, and the state machine. `GatewayPairingClient.run` is the
// one thin client that uses a socket. The machine gets every event, so tests drive it without a network.

/// The fixed values of pairing, and the pure functions it needs.
public enum GatewayPairing {
    /// The offer's `version`. The gateway refuses any other.
    public static let offerVersion = 1
    /// The path of the pairing socket, on the same host as the code's address.
    public static let path = "/pair"
    /// Any message the phone reads is at most this many bytes. The gateway's own messages are much smaller.
    public static let maxMessageBytes = 8 * 1024
    /// The window of the Mac: five minutes. The phone gives up at the same time, so a stuck screen cannot hold
    /// a key nobody will use.
    public static let timeoutSeconds: Double = 300
    /// The first line of the digits' input. A change here changes the six digits on both sides.
    public static let digitsDomain = "acpcode-pair-v2"
    /// The first line of the commitment's input. A change here changes the commitment on both sides.
    public static let commitDomain = "acpcode-pair-commit-v2"

    /// The commitment the Mac sends before the phone offers: SHA-256 hex of `acpcode-pair-commit-v2`, the gateway id
    /// and the nonce, joined by newlines with no newline at the end. The phone checks the nonce and gateway id of
    /// the Mac's check against it. A man in the middle cannot change either one after it has seen the phone's key.
    public static func commitment(gatewayId: String, nonce: String) -> String {
        let line = [commitDomain, gatewayId, nonce].joined(separator: "\n")
        return hexString(Data(SHA256.hash(data: Data(line.utf8))))
    }

    /// The six digits that both sides show. The phone computes them from the nonce and gateway id that the commitment
    /// has already checked, and its own public key. A man in the middle that swaps the key changes the digits. It has to
    /// send its own key before it sees the Mac's nonce, and to commit to the phone's nonce before it sees the phone's
    /// key, so the two numbers match only by chance.
    ///
    /// SHA-256 of `acpcode-pair-v2`, the gateway id, the nonce, the SHA-256 hex of the key's SubjectPublicKeyInfo
    /// DER, and the SHA-256 hex of the secret as its 43 characters (UTF-8), joined by newlines with no newline at the
    /// end. The first four bytes, read as a big-endian number, modulo 1,000,000, with leading zeros.
    public static func digits(gatewayId: String, nonce: String, publicKeySPKI: Data, secret: String) -> String {
        let lines = [
            digitsDomain,
            gatewayId,
            nonce,
            hexString(Data(SHA256.hash(data: publicKeySPKI))),
            hexString(Data(SHA256.hash(data: Data(secret.utf8)))),
        ]
        let digest = Array(SHA256.hash(data: Data(lines.joined(separator: "\n").utf8)))
        let value = UInt32(digest[0]) << 24 | UInt32(digest[1]) << 16 | UInt32(digest[2]) << 8 | UInt32(digest[3])
        return String(format: "%06d", Int(value % 1_000_000))
    }

    /// The offer message, as JSON text. The name is cleaned first (see `cleanName`).
    public static func offerJSON(name: String, publicKeyPEM: String) throws -> String {
        let object: [String: Any] = [
            "type": "offer",
            "version": offerVersion,
            "name": cleanName(name),
            "publicKey": publicKeyPEM,
        ]
        let data = try JSONSerialization.data(withJSONObject: object, options: [.sortedKeys])
        return String(decoding: data, as: UTF8.self)
    }

    /// The phone's name as the Mac shows it: control, format and separator characters removed, trimmed, at most
    /// 64 bytes, and "iPhone" when nothing is left.
    public static func cleanName(_ raw: String) -> String {
        var kept = ""
        for scalar in raw.unicodeScalars {
            switch scalar.properties.generalCategory {
            case .control, .format, .lineSeparator, .paragraphSeparator, .unassigned, .privateUse, .surrogate:
                continue
            default:
                kept.unicodeScalars.append(scalar)
            }
        }
        var text = kept.trimmingCharacters(in: .whitespacesAndNewlines)
        while text.utf8.count > 64 { text.removeLast() }
        return text.isEmpty ? "iPhone" : text
    }

    static func hexString(_ data: Data) -> String {
        data.map { String(format: "%02x", $0) }.joined()
    }

    /// A nonce is 32 lowercase hex digits, as the gateway makes it.
    static func isNonce(_ text: String) -> Bool {
        isLowerHex(text, count: 32)
    }

    /// A commitment is 64 lowercase hex digits: a SHA-256 in hex.
    static func isCommitment(_ text: String) -> Bool {
        isLowerHex(text, count: 64)
    }

    private static func isLowerHex(_ text: String, count: Int) -> Bool {
        text.utf8.count == count && text.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
    }
}

/// One message from the Mac. Anything else is a protocol error.
public enum GatewayPairingMessage: Equatable, Sendable {
    case hello(commit: String)
    case check(nonce: String, gatewayId: String)
    case paired(GatewayPairedDevice)
    case refused(reason: String)

    /// Reads one text message. A message that is too large, not JSON, or not in this shape is nil.
    public static func decode(_ text: String) -> GatewayPairingMessage? {
        guard text.utf8.count <= GatewayPairing.maxMessageBytes,
              let data = text.data(using: .utf8),
              let object = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let type = object["type"] as? String
        else { return nil }
        switch type {
        case "hello":
            guard let commit = object["commit"] as? String, GatewayPairing.isCommitment(commit) else { return nil }
            return .hello(commit: commit)
        case "check":
            guard let nonce = object["nonce"] as? String, GatewayPairing.isNonce(nonce),
                  let gatewayId = object["gatewayId"] as? String, GatewayDeviceSignature.isGatewayID(gatewayId)
            else { return nil }
            return .check(nonce: nonce, gatewayId: gatewayId)
        case "paired":
            guard let token = object["token"] as? String, isToken(token),
                  let device = object["device"] as? String, GatewayDeviceSignature.isDeviceID(device),
                  let identity = object["identity"] as? String, isIdentity(identity),
                  let gatewayId = object["gatewayId"] as? String, GatewayDeviceSignature.isGatewayID(gatewayId)
            else { return nil }
            return .paired(GatewayPairedDevice(token: token, device: device, identity: identity, gatewayId: gatewayId))
        case "refused":
            guard let reason = object["reason"] as? String else { return nil }
            return .refused(reason: reason)
        default:
            return nil
        }
    }

    /// A token is printable ASCII with no space, 1 to 512 bytes. It is never shown or logged.
    static func isToken(_ text: String) -> Bool {
        (1...512).contains(text.utf8.count) && text.unicodeScalars.allSatisfy { (0x21...0x7e).contains($0.value) }
    }

    /// An identity is 1 to 64 bytes with no control character.
    static func isIdentity(_ text: String) -> Bool {
        (1...64).contains(text.utf8.count) && text.unicodeScalars.allSatisfy { $0.value >= 0x20 && $0.value != 0x7f }
    }
}

/// What the Mac gives the phone when pairing succeeds. The token is the phone's own, shown nowhere.
public struct GatewayPairedDevice: Equatable, Sendable {
    public let token: String
    public let device: String
    public let identity: String
    public let gatewayId: String

    public init(token: String, device: String, identity: String, gatewayId: String) {
        self.token = token
        self.device = device
        self.identity = identity
        self.gatewayId = gatewayId
    }
}

/// The token is left out of every description, so printing a value or a state cannot log it (K7).
extension GatewayPairedDevice: CustomReflectable {
    public var customMirror: Mirror {
        Mirror(self, children: ["device": device, "identity": identity, "gatewayId": gatewayId])
    }
}

/// Why pairing did not finish. Each has one plain sentence for the person.
public enum GatewayPairingFailure: Equatable, Sendable {
    case declined
    case expired
    case used
    case badKey
    case badOffer
    case rateLimited
    case unreachable
    case closed
    case protocolError
    case timedOut
    case cancelled
    /// The check did not match the commitment the Mac sent first. Nothing is shown and nothing is saved.
    case commitMismatch

    /// The Mac's own reason, as it sends it in `refused`.
    init(refusal reason: String) {
        switch reason {
        case "declined": self = .declined
        case "expired": self = .expired
        case "used": self = .used
        case "bad_key": self = .badKey
        case "bad_offer": self = .badOffer
        default: self = .protocolError
        }
    }

    public var message: String {
        switch self {
        case .declined: return "The Mac did not confirm this phone, so it was not paired."
        case .expired: return "This code has expired. Run pair again on your Mac."
        case .used: return "This code has expired or was already used. Run pair again on your Mac."
        case .badKey: return "The gateway did not accept this phone's key. Try again."
        case .badOffer: return "The gateway did not accept this phone's request. Update ACP Code or the gateway, then try again."
        case .rateLimited: return "Too many tries from this phone. Wait a few minutes, then run pair again on your Mac."
        case .unreachable: return "Could not reach the gateway at this address. Check the address and your connection."
        case .closed: return "The connection to the gateway ended before pairing finished. Run pair again on your Mac."
        case .protocolError: return "The gateway sent an answer this app does not understand. Update ACP Code or the gateway."
        case .timedOut: return "Pairing took too long. Run pair again on your Mac."
        case .cancelled: return "Pairing was cancelled. Nothing was saved."
        case .commitMismatch: return "This connection is not safe: the gateway's answers do not match, so nothing was saved."
        }
    }
}

/// Where pairing stands. `waiting` is the one where the six digits are shown.
public enum GatewayPairingState: Equatable, Sendable {
    case connecting
    case waiting(digits: String)
    case paired(GatewayPairedDevice)
    case failed(GatewayPairingFailure)

    public var isFinished: Bool {
        switch self {
        case .paired, .failed: return true
        case .connecting, .waiting: return false
        }
    }
}

/// The pairing states and their moves, with no socket. Every message or event the phone sees goes through here,
/// so a message out of order is a failure, and a nonce or gateway id that does not make the commitment never shows
/// digits. The machine cannot tell whether the far end is the person's Mac: `paired` needs no tap on the phone, so
/// that rests on TLS.
///
/// The order is fixed: the Mac's `hello` first, then the phone's offer (`offerSent`), then the Mac's `check`, which
/// must match the commitment in the hello. Only then are digits shown. A `paired` must come after that, for the
/// same gateway id.
public struct GatewayPairingMachine: Equatable, Sendable {
    public private(set) var state: GatewayPairingState = .connecting
    private let publicKeySPKI: Data
    private let secret: String
    private var commitment: String?
    private var offered = false
    private var checkedGatewayID: String?

    /// `publicKeySPKI` is the phone's new key as SubjectPublicKeyInfo DER. `secret` is the code's secret.
    public init(publicKeySPKI: Data, secret: String) {
        self.publicKeySPKI = publicKeySPKI
        self.secret = secret
    }

    /// True from the Mac's hello until the offer is sent. The phone may send its key only while this is true.
    public var offerAllowed: Bool {
        commitment != nil && !offered && !state.isFinished
    }

    /// The Mac's message. `hello` is accepted once, before the offer. `check` is accepted once, after the offer, and
    /// only if it matches the commitment. `paired` only after the check, and only for the same gateway id. `refused`
    /// at any point before the phone is paired.
    public mutating func receive(_ message: GatewayPairingMessage) {
        guard !state.isFinished else { return }
        switch message {
        case .hello(let commit):
            guard commitment == nil, !offered, state == .connecting else { return fail(.protocolError) }
            commitment = commit
        case .check(let nonce, let gatewayId):
            guard state == .connecting, offered, let committed = commitment else { return fail(.protocolError) }
            guard GatewayPairing.commitment(gatewayId: gatewayId, nonce: nonce) == committed else { return fail(.commitMismatch) }
            checkedGatewayID = gatewayId
            let digits = GatewayPairing.digits(gatewayId: gatewayId, nonce: nonce, publicKeySPKI: publicKeySPKI, secret: secret)
            state = .waiting(digits: digits)
        case .paired(let device):
            guard case .waiting = state, device.gatewayId == checkedGatewayID else { return fail(.protocolError) }
            state = .paired(device)
        case .refused(let reason):
            fail(GatewayPairingFailure(refusal: reason))
        }
    }

    /// The client has sent the offer. It may do so once, and only after the Mac's hello.
    public mutating func offerSent() {
        guard offerAllowed else { return fail(.protocolError) }
        offered = true
    }

    /// The socket closed. Before the phone is paired that is a failure.
    public mutating func socketClosed() { fail(.closed) }

    /// The handshake was refused. 401 is a used or expired code; 429 is the Mac's limit on this phone.
    public mutating func handshakeRefused(status: Int) {
        switch status {
        case 401: fail(.used)
        case 429: fail(.rateLimited)
        default: fail(.unreachable)
        }
    }

    public mutating func unreachable() { fail(.unreachable) }
    public mutating func protocolError() { fail(.protocolError) }
    public mutating func timedOut() { fail(.timedOut) }
    public mutating func cancelled() { fail(.cancelled) }

    private mutating func fail(_ failure: GatewayPairingFailure) {
        guard !state.isFinished else { return }
        state = .failed(failure)
    }
}

/// The secret is left out of every description (K7).
extension GatewayPairingMachine: CustomReflectable {
    public var customMirror: Mirror { Mirror(self, children: ["state": state]) }
}

extension GatewayPairingClient.Request: CustomReflectable {
    public var customMirror: Mirror { Mirror(self, children: ["url": url, "name": name]) }
}

/// The socket side of pairing. It opens the socket, sends the offer, feeds every message to the machine, and
/// returns the final state. It never saves anything; the caller saves a `paired` result or deletes the key.
public enum GatewayPairingClient {
    public struct Request: Sendable {
        /// `wss://<address>/pair`.
        public let url: URL
        public let secret: String
        /// Extra headers, such as Cloudflare Access ones for this server. The Bearer header is added here.
        public let headers: [String: String]
        public let publicKeySPKI: Data
        public let publicKeyPEM: String
        public let name: String

        public init(url: URL, secret: String, headers: [String: String] = [:], publicKeySPKI: Data, publicKeyPEM: String, name: String) {
            self.url = url
            self.secret = secret
            self.headers = headers
            self.publicKeySPKI = publicKeySPKI
            self.publicKeyPEM = publicKeyPEM
            self.name = name
        }
    }

    /// Runs one pairing. `onWaiting` is called once, with the six digits, when the Mac's check arrives.
    /// Cancelling the calling task closes the socket and returns `.failed(.cancelled)`.
    public static func run(
        _ request: Request,
        provider: WebSocketProviding,
        onWaiting: @escaping @Sendable (String) -> Void
    ) async -> GatewayPairingState {
        let connection = provider.makeConnection(url: request.url)
        let flags = RunFlags()

        let timer = Task {
            try? await Task.sleep(for: .seconds(GatewayPairing.timeoutSeconds))
            guard !Task.isCancelled else { return }
            flags.markTimedOut()
            await connection.close()
        }
        defer { timer.cancel() }

        return await withTaskCancellationHandler {
            let state = await converse(request, over: connection, flags: flags, onWaiting: onWaiting)
            // Every way out closes the socket; a connect that failed can still hold one.
            await connection.close()
            return state
        } onCancel: {
            flags.markCancelled()
            Task { await connection.close() }
        }
    }

    private static func converse(
        _ request: Request,
        over connection: WebSocketConnection,
        flags: RunFlags,
        onWaiting: @Sendable (String) -> Void
    ) async -> GatewayPairingState {
        var machine = GatewayPairingMachine(publicKeySPKI: request.publicKeySPKI, secret: request.secret)
        let offerText: String
        do {
            offerText = try GatewayPairing.offerJSON(name: request.name, publicKeyPEM: request.publicKeyPEM)
        } catch {
            machine.protocolError()
            return machine.state
        }
        var headers = request.headers
        headers["Authorization"] = "Bearer \(request.secret)"
        do {
            try await connection.connect(headers: headers)
        } catch {
            applyEnd(flags, to: &machine) { machine in
                if let transport = error as? NativeWebSocketConnection.NativeWebSocketError,
                   case .invalidStatusCode(let status) = transport {
                    machine.handshakeRefused(status: status)
                } else {
                    machine.unreachable()
                }
            }
            return machine.state
        }
        // A cancel or the timer that came while connecting found no socket to close. Without this the loop
        // below would wait for a message that nobody wants.
        if flags.isCancelled || flags.isTimedOut {
            applyEnd(flags, to: &machine) { $0.socketClosed() }
            return machine.state
        }
        var announced = false
        while !machine.state.isFinished {
            // The key goes out only after the Mac's hello, and once. The machine says when.
            if machine.offerAllowed {
                do {
                    try await connection.send(text: offerText)
                } catch {
                    applyEnd(flags, to: &machine) { $0.unreachable() }
                    break
                }
                machine.offerSent()
                continue
            }
            let event: WebSocketEvent
            do {
                event = try await connection.receive()
            } catch {
                applyEnd(flags, to: &machine) { $0.socketClosed() }
                break
            }
            switch event {
            case .connected:
                break
            case .text(let text):
                if let message = GatewayPairingMessage.decode(text) {
                    machine.receive(message)
                } else {
                    machine.protocolError()
                }
            case .binary:
                machine.protocolError()
            case .closed:
                applyEnd(flags, to: &machine) { $0.socketClosed() }
            }
            if !announced, case .waiting(let digits) = machine.state {
                announced = true
                onWaiting(digits)
            }
        }
        return machine.state
    }

    /// A cancel or the timer decides why the socket ended, before the socket's own answer does. The timer closes the
    /// socket, so without this the close would be reported as a generic failure.
    private static func applyEnd(_ flags: RunFlags, to machine: inout GatewayPairingMachine, otherwise: (inout GatewayPairingMachine) -> Void) {
        if flags.isCancelled { machine.cancelled() }
        else if flags.isTimedOut { machine.timedOut() }
        else { otherwise(&machine) }
    }

    /// Flags set from the timer and the cancel handler, which run on other tasks.
    private final class RunFlags: @unchecked Sendable {
        private let lock = NSLock()
        private var timedOut = false
        private var cancelled = false

        var isTimedOut: Bool { lock.withLock { timedOut } }
        var isCancelled: Bool { lock.withLock { cancelled } }
        func markTimedOut() { lock.withLock { timedOut = true } }
        func markCancelled() { lock.withLock { cancelled = true } }
    }
}
