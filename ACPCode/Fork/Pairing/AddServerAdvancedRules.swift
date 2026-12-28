import Foundation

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
