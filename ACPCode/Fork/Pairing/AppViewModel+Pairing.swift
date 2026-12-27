import ACPClient
import Foundation

// The app's servers, as a pairing writes them (Fork/Pairing/PairingSave.swift). A paired gateway is always wss,
// and its other settings are the server's own: a replacement keeps them.
extension AppViewModel: PairingServerWriter {
    func addPairedServer(id: UUID, name: String, host: String, token: String, clientIdentity: SecIdentity?) throws {
        // The certificate is saved first, and a failure throws, so the pairing undoes its key before anything is
        // listed (simplify 7a). The record is saved next; if that fails the certificate is removed again.
        if let clientIdentity {
            try saveClientIdentity(clientIdentity, id)
        }
        do {
            try persistPairedRecord(id: id, name: name, host: host, token: token)
        } catch {
            try? ClientIdentityStore.shared.delete(serverId: id)
            throw error
        }
        addServer(
            name: name,
            scheme: "wss",
            host: host,
            token: token,
            cfAccessClientId: "",
            cfAccessClientSecret: "",
            workingDirectory: "",
            id: id
        )
    }

    private func persistPairedRecord(id: UUID, name: String, host: String, token: String) throws {
        let address = normalizeEndpointInput(scheme: "wss", host: host)
        try serverLifecycleController.persistServer(ACPServerConfiguration(
            id: id,
            name: name.isEmpty ? "\(address.scheme)://\(address.host)" : name,
            scheme: address.scheme,
            host: address.host,
            token: token,
            cfAccessClientId: "",
            cfAccessClientSecret: "",
            workingDirectory: ""
        ))
    }

    func updatePairedServer(_ original: ACPServerConfiguration, token: String) throws {
        var saved = original
        saved.scheme = "wss"
        saved.token = token
        try serverLifecycleController.persistServer(saved)
        updateServer(original.id, with: validated(from: original, scheme: "wss", token: token))
    }

    func restorePairedServer(_ original: ACPServerConfiguration) throws {
        updateServer(original.id, with: validated(from: original, scheme: original.scheme, token: original.token))
    }

    /// A server's settings as a validated configuration, with the given scheme and token. The client certificate
    /// is kept as it is stored, and is not changed by a pairing.
    private func validated(from server: ACPServerConfiguration, scheme: String, token: String) -> ValidatedServerConfiguration {
        ValidatedServerConfiguration(
            name: server.name,
            scheme: scheme,
            host: server.host,
            token: token,
            cfAccessClientId: server.cfAccessClientId,
            cfAccessClientSecret: server.cfAccessClientSecret,
            workingDirectory: server.workingDirectory,
            serverType: server.serverType,
            agentInfo: nil,
            localOnly: server.localOnly,
            spkiPins: server.spkiPins,
            clientIdentity: ClientIdentityStore.shared.load(serverId: server.id),
            clientIdentityChanged: false
        )
    }
}
