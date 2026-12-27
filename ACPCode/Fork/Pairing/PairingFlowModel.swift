import ACPClient
import Foundation
import UIKit

/// One pairing, from a scanned code to a saved server (stage 3 of the simplification plan, D-177). The model makes the
/// phone's key before it connects, shows the six digits from the Mac's check, and saves everything or nothing. Every
/// way out that is not a saved pairing deletes the key made for it.
@MainActor
final class PairingFlowModel: ObservableObject, Identifiable {
    static let notSavedMessage = "This pairing could not be saved, so nothing was changed. Run pair again on your Mac."

    enum Phase: Equatable {
        /// The address already has a server. The person says whether to replace its key and token.
        case askReplace(name: String)
        case connecting
        /// The six digits to compare with the Mac's.
        case confirm(digits: String)
        case paired(name: String)
        /// One plain sentence, from the gateway's failure or the app's own check.
        case failed(String)
    }

    /// Runs the socket side. The default opens the real connection; tests pass a scripted one.
    typealias Runner = (GatewayPairingClient.Request, TransportTLSOptions, @escaping @Sendable (String) -> Void) async -> GatewayPairingState

    let id = UUID()
    let code: PairingCode
    let target: PairingTarget
    @Published private(set) var phase: Phase
    /// Set once the pairing is saved. The view uses it to open the server.
    private(set) var savedServerId: UUID?
    /// True after a failure that a client certificate may fix. A gateway behind mutual TLS refuses a phone without
    /// one, and a new server has none yet. An existing server uses its own.
    @Published private(set) var canAddCertificate = false
    /// The certificate added for a new server. It is saved with that server.
    private var clientIdentity: SecIdentity?

    private let writer: PairingServerWriter
    private let keys: DeviceKeyStore
    private let defaults: UserDefaults
    private let run: Runner
    /// The key made for this pairing, under a temporary id until the server is known.
    private let keyId = UUID()
    /// The name the server will have: the existing one, or the code's name, or its address.
    private let serverName: String
    private var task: Task<Void, Never>?

    /// `fixedServerId` is the server the pairing is for, when it is started from that server's own screen. Without it
    /// the server is the one with the code's address, if there is one.
    init(
        code: PairingCode,
        writer: PairingServerWriter,
        fixedServerId: UUID? = nil,
        keys: DeviceKeyStore = KeychainDeviceKeyStore(),
        defaults: UserDefaults = .standard,
        run: @escaping Runner = PairingFlowModel.liveRun
    ) {
        self.code = code
        self.writer = writer
        self.keys = keys
        self.defaults = defaults
        self.run = run

        let resolved = fixedServerId.map { PairingTarget.existing($0) }
            ?? PairingTarget.matching(host: code.host, in: writer.servers)
        target = resolved
        switch resolved {
        case .newServer:
            serverName = code.name ?? code.host
            phase = .connecting
        case .existing(let id):
            guard let server = writer.servers.first(where: { $0.id == id }) else {
                serverName = code.host
                phase = .failed("That server is no longer saved. Nothing was changed.")
                return
            }
            serverName = server.name
            if PairingTarget.sameAddress(server.host, code.host) {
                phase = .askReplace(name: server.name)
            } else {
                phase = .failed("This code is for another address. Use the code from the Mac for this server.")
            }
        }
    }

    /// The live runner: the pairing socket with the server's own TLS settings (pins and client identity).
    static let liveRun: Runner = { request, tls, onWaiting in
        await GatewayPairingClient.run(request, provider: URLSessionWebSocketProvider(tls: tls), onWaiting: onWaiting)
    }

    /// Starts a new-server pairing. It does nothing for a replacement, which waits for `confirmReplace`.
    func start() {
        guard task == nil, case .connecting = phase else { return }
        begin()
    }

    /// The person chose to replace the existing server's key and token.
    func confirmReplace() {
        guard task == nil, case .askReplace = phase else { return }
        phase = .connecting
        begin()
    }

    /// Stops the pairing. The key made for it is removed when the run ends. Nothing is saved.
    func cancel() {
        task?.cancel()
    }

    /// Tries the same code again with a client certificate. A refused TLS connection never reached the gateway, so
    /// the code is still good.
    func retry(clientIdentity: SecIdentity) {
        guard canAddCertificate else { return }
        canAddCertificate = false
        self.clientIdentity = clientIdentity
        phase = .connecting
        begin()
    }

    private func begin() {
        let existing = existingServer
        guard let url = URL(string: "wss://\(code.host)\(GatewayPairing.path)") else {
            phase = .failed(GatewayPairingFailure.unreachable.message)
            return
        }
        // The same rule as for a normal connection (FR-11), before a key is made or anything is sent.
        if let refusal = TransportPolicy.check(url: url, localOnly: existing?.localOnly ?? false) {
            phase = .failed(refusal.localizedDescription)
            return
        }
        let key: DeviceSigningKey
        do {
            // Noted first, so a key left by an app that is killed here is removed at the next start.
            Self.note(keyId, in: defaults)
            key = try keys.makeKey(serverId: keyId)
        } catch {
            Self.forget(keyId, in: defaults)
            phase = .failed("This iPhone cannot make a key for pairing. Check that a passcode is set.")
            return
        }
        let request = GatewayPairingClient.Request(
            url: url,
            secret: code.secret,
            headers: Self.accessHeaders(existing),
            publicKeySPKI: key.publicKeyDER,
            publicKeyPEM: DeviceKeyFormat.pem(spki: key.publicKeyDER),
            name: UIDevice.current.name
        )
        let tls = existing?.tlsOptions() ?? TransportTLSOptions(clientIdentity: clientIdentity)
        task = Task {
            let state = await self.run(request, tls) { digits in
                Task { @MainActor [weak self] in self?.showDigits(digits) }
            }
            self.finish(state)
        }
    }

    private var existingServer: ACPServerConfiguration? {
        guard case .existing(let id) = target else { return nil }
        return writer.servers.first { $0.id == id }
    }

    private func showDigits(_ digits: String) {
        guard case .connecting = phase else { return }
        phase = .confirm(digits: digits)
    }

    private func finish(_ state: GatewayPairingState) {
        // A cancel wins over an answer that was already on its way: the person saw "Cancel", so nothing is saved.
        let state = Task.isCancelled ? .failed(.cancelled) : state
        task = nil
        defer { Self.forget(keyId, in: defaults) }
        switch state {
        case .paired(let device):
            let save = PairingSave(writer: writer, keys: keys, defaults: defaults, keyId: keyId,
                                   target: target, name: serverName, host: code.host, clientIdentity: clientIdentity)
            do {
                savedServerId = try save.commit(device)
                phase = .paired(name: serverName)
            } catch {
                phase = .failed(Self.notSavedMessage)
            }
        case .failed(let failure):
            try? keys.deleteKey(serverId: keyId)
            phase = .failed(failure.message)
            canAddCertificate = target == .newServer && (failure == .unreachable || failure == .closed)
        case .connecting, .waiting:
            try? keys.deleteKey(serverId: keyId)
            phase = .failed(GatewayPairingFailure.protocolError.message)
        }
    }

    // MARK: A key left by a killed app

    private static let pendingKeys = "acpcode.pairing.pendingKeys"

    private static func note(_ id: UUID, in defaults: UserDefaults) {
        defaults.set((defaults.stringArray(forKey: pendingKeys) ?? []) + [id.uuidString], forKey: pendingKeys)
    }

    private static func forget(_ id: UUID, in defaults: UserDefaults) {
        let rest = (defaults.stringArray(forKey: pendingKeys) ?? []).filter { $0 != id.uuidString }
        if rest.isEmpty {
            defaults.removeObject(forKey: pendingKeys)
        } else {
            defaults.set(rest, forKey: pendingKeys)
        }
    }

    /// Removes what a pairing left behind when the app was killed in the middle of it. Call it at app start, when no
    /// pairing can be running. A server that was saved keeps its key.
    static func removeLeftoverKeys(
        servers: [ACPServerConfiguration],
        keys: DeviceKeyStore = KeychainDeviceKeyStore(),
        defaults: UserDefaults = .standard
    ) {
        let saved = Set(servers.map(\.id.uuidString))
        for text in defaults.stringArray(forKey: pendingKeys) ?? [] where !saved.contains(text) {
            guard let id = UUID(uuidString: text) else { continue }
            try? keys.deleteKey(serverId: id)
            DeviceApprovalPins.remove(serverId: id, defaults: defaults)
        }
        defaults.removeObject(forKey: pendingKeys)
    }

    /// The Cloudflare Access headers of an existing server, when it has them. A new server has none yet.
    private static func accessHeaders(_ server: ACPServerConfiguration?) -> [String: String] {
        guard let server else { return [:] }
        var headers: [String: String] = [:]
        let clientId = server.cfAccessClientId.trimmingCharacters(in: .whitespacesAndNewlines)
        let secret = server.cfAccessClientSecret.trimmingCharacters(in: .whitespacesAndNewlines)
        if !clientId.isEmpty { headers["CF-Access-Client-Id"] = clientId }
        if !secret.isEmpty { headers["CF-Access-Client-Secret"] = secret }
        return headers
    }
}
