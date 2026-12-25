import Foundation

/// What a scanned or pasted code fills in the add-server form (PLAN 27.1). Pure, so the rules are tested
/// without a view. The result is only a starting point: Save still goes through the normal validation,
/// transport policy, Keychain storage and summary.
struct PairingFormPlan: Equatable {
    let name: String
    /// `host` or `host:port`, the way the Address field holds it.
    let host: String
    let token: String
    /// A paired gateway always uses TLS, and it is never "Local only" (FR-11).
    let scheme = "wss"
    let localOnly = false
    /// The server that already has this address, when there is one. The code offers to replace its
    /// token instead of adding a second server for the same gateway.
    let existingServerId: UUID?

    static func make(_ code: PairingCode, existing: [ACPServerConfiguration]) -> PairingFormPlan {
        let match = existing.first { sameAddress($0.host, code.host) }
        return PairingFormPlan(
            name: code.name ?? code.host,
            host: code.host,
            token: code.token,
            existingServerId: match?.id
        )
    }

    /// Two addresses name one server when they match ignoring case and a trailing slash.
    static func sameAddress(_ a: String, _ b: String) -> Bool {
        normalizedAddress(a) == normalizedAddress(b)
    }

    private static func normalizedAddress(_ value: String) -> String {
        var text = value.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        while text.hasSuffix("/") { text.removeLast() }
        return text
    }
}

/// Which advanced settings hold a value. The Advanced group opens by itself when one does (PLAN 27.1).
enum AddServerAdvancedRules {
    static func hasValue(
        scheme: String,
        localOnly: Bool,
        spkiPins: String,
        hasClientIdentity: Bool,
        workingDirectory: String,
        cfAccessClientId: String,
        cfAccessClientSecret: String,
        serverType: ServerType
    ) -> Bool {
        scheme != "wss"
            || localOnly
            || !spkiPins.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            || hasClientIdentity
            || !workingDirectory.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            || !cfAccessClientId.isEmpty
            || !cfAccessClientSecret.isEmpty
            || serverType != .acp
    }
}
