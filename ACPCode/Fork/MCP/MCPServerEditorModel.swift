import Foundation
import ACPClient

// The form for one gateway MCP server (FR-94, FR-95). It holds the values the person typed, checks them, shows the
// summary before Face ID, and clears every secret value once the change is saved or the form closes.

/// One header or variable row. `value` is what the person typed; empty means "keep the stored value" on an edit.
struct MCPEditablePair: Identifiable, Equatable {
    let id = UUID()
    var name: String
    var value: String
    /// True for a row that came from the stored server. The value is then never shown.
    var stored: Bool
}

@MainActor
final class MCPServerEditorModel: ObservableObject {
    @Published var name: String
    @Published var transport: String
    @Published var url: String
    @Published var command: String
    @Published var argumentsText: String
    @Published var headers: [MCPEditablePair]
    @Published var env: [MCPEditablePair]
    @Published var hostsText: String
    @Published var defaultEnabled: Bool
    @Published private(set) var problems: [String] = []
    @Published private(set) var saving = false

    let original: GatewayMCPServer?
    /// A stdio entry the person moved from this phone. Only its names carry over; values are typed again.
    private let admin: GatewayMCPAdminModel

    init(original: GatewayMCPServer?, admin: GatewayMCPAdminModel, prefill: GatewayMCPEntryDraft? = nil) {
        self.original = original
        self.admin = admin
        if let original {
            name = original.name
            transport = original.transport == "stdio" ? "stdio" : "http"
            url = original.url ?? ""
            command = ""
            argumentsText = ""
            headers = original.headerNames.map { MCPEditablePair(name: $0, value: "", stored: true) }
            env = original.envNames.map { MCPEditablePair(name: $0, value: "", stored: true) }
            hostsText = original.allowedDomains.joined(separator: "\n")
            defaultEnabled = original.defaultEnabled
        } else if let prefill {
            name = prefill.name
            transport = prefill.transport
            url = prefill.url ?? ""
            command = prefill.command ?? ""
            argumentsText = (prefill.args ?? []).joined(separator: "\n")
            headers = (prefill.headers ?? []).map { MCPEditablePair(name: $0.name, value: "", stored: false) }
            env = (prefill.env ?? []).map { MCPEditablePair(name: $0.name, value: "", stored: false) }
            hostsText = prefill.allowedDomains.joined(separator: "\n")
            defaultEnabled = prefill.defaultEnabled
        } else {
            name = ""
            transport = "http"
            url = "https://"
            command = ""
            argumentsText = ""
            headers = []
            env = []
            hostsText = ""
            defaultEnabled = true
        }
    }

    var isEditing: Bool { original != nil }

    /// An agent's program is not shown or sent: the gateway keeps it.
    var keepsProgram: Bool { MCPAdminRules.keepsStoredProgram(original) }

    /// The draft as the gateway will receive it. Values typed in a stored row are sent only when typed, so a
    /// kept value is never sent again. The phone does not know a saved program's arguments: an empty box on a
    /// program that has some is "not typed yet" (nil), not "none", so they are never dropped without a word.
    func draft() -> GatewayMCPEntryDraft {
        let isHTTP = transport == "http"
        func pairs(_ rows: [MCPEditablePair]) -> [GatewayMCPPair] {
            rows.map { GatewayMCPPair(name: $0.name.trimmingCharacters(in: .whitespaces), value: $0.value.isEmpty ? nil : $0.value) }
        }
        let args = argumentsText.split(whereSeparator: \.isNewline).map { String($0) }
        // Untouched arguments and variables are left out of the entry: the gateway keeps them while the program is
        // unchanged (plan 27.2, fix 2). Changed allowed hosts need every secret again, so nothing is left out then.
        let argsKept = original != nil && args.isEmpty
        return GatewayMCPEntryDraft(
            id: original?.id,
            name: name.trimmingCharacters(in: .whitespacesAndNewlines),
            transport: isHTTP ? "http" : "stdio",
            url: isHTTP ? url.trimmingCharacters(in: .whitespaces) : nil,
            command: isHTTP || keepsProgram ? nil : command.trimmingCharacters(in: .whitespaces),
            args: isHTTP || keepsProgram || argsKept ? nil : args,
            headers: isHTTP ? pairs(headers) : [],
            env: isHTTP || keepsProgram ? [] : (variablesKept ? nil : pairs(env)),
            defaultEnabled: defaultEnabled,
            // The gateway keeps hosts for a program only.
            allowedDomains: isHTTP ? [] : hosts(),
            signInHelp: original?.signInHelp
        )
    }

    /// True when a saved program's allowed hosts differ from the form. The gateway then needs its secrets again.
    var hostsChangedForProgram: Bool {
        guard let original, original.transport == "stdio", transport == "stdio" else { return false }
        return Set(hosts()) != Set(original.allowedDomains.map { $0.lowercased() })
    }

    /// True when the variables are untouched on a saved program: the same names, every value empty, and the hosts
    /// unchanged. Then the list is left out and the gateway keeps the stored values.
    var variablesKept: Bool {
        guard let original, transport == "stdio", !hostsChangedForProgram else { return false }
        let names = env.map { $0.name.trimmingCharacters(in: .whitespaces) }
        return env.allSatisfy { $0.stored && $0.value.isEmpty } && Set(names) == Set(original.envNames)
    }

    /// The hosts, one per line, lower case, without blanks.
    func hosts() -> [String] {
        hostsText.split(whereSeparator: \.isNewline)
            .map { $0.trimmingCharacters(in: .whitespaces).lowercased() }
            .filter { !$0.isEmpty }
    }

    /// Runs the form's rules and stores the problems. Returns true when the form may be saved.
    @discardableResult
    func check() -> Bool {
        problems = MCPAdminRules.problems(for: draft(), original: original)
        return problems.isEmpty
    }

    /// The lines the person reads before Face ID.
    func summary() -> [String] { MCPAdminRules.summary(for: draft(), original: original) }

    /// Saves after the person has read the summary and passed Face ID. Clears every secret value once it is saved.
    /// A cancelled Face ID or a refused save keeps what was typed, so the person can try again.
    func confirmSave() async throws -> String {
        saving = true
        defer { saving = false }
        let id = try await admin.save(draft())
        clearSecrets()
        return id
    }

    /// Removes every value typed into the form. Names are kept so the person can see what was there.
    func clearSecrets() {
        headers = headers.map { MCPEditablePair(name: $0.name, value: "", stored: $0.stored) }
        env = env.map { MCPEditablePair(name: $0.name, value: "", stored: $0.stored) }
    }
}
