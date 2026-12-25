import Foundation
import ACPClient

// The checks the phone makes before it asks for Face ID. They are plain rules on the form: the gateway checks
// the same things again and refuses with its own reason. Nothing here names a value in its text.

/// What a server draft must satisfy before it is signed.
enum MCPAdminRules {
    static let maxNameLength = 80

    /// True when the saved entry is a program an agent imported. Its program fields are hidden, and an edit
    /// sends no program, so the gateway keeps the stored one. Only name, allowed domains and default change.
    static func keepsStoredProgram(_ original: GatewayMCPServer?) -> Bool {
        guard let original else { return false }
        return original.transport == "stdio" && (original.source?.hasPrefix("agent:") ?? false)
    }

    /// The problems with a draft, in the order the form shows them. An empty list means the draft may be signed.
    /// `original` is the saved server being edited, or nil for a new one. The phone never receives a stored
    /// program, so an edited program must be typed again.
    static func problems(for draft: GatewayMCPEntryDraft, original: GatewayMCPServer?) -> [String] {
        var out: [String] = []
        let name = draft.name.trimmingCharacters(in: .whitespacesAndNewlines)
        if name.isEmpty {
            out.append("Give the server a name.")
        } else if name.count > maxNameLength || name.contains("\n") {
            out.append("The name must be one line of up to \(maxNameLength) characters.")
        }
        let isEdit = original != nil
        let addressChanged = isEdit && draft.transport == "http" && draft.url != original?.url
        switch draft.transport {
        case "http":
            out += urlProblems(draft.url)
            let headers = draft.headers ?? []
            out += pairProblems(headers, list: "header")
            if addressChanged {
                out += headers.filter { ($0.value ?? "").isEmpty }.map { "Type the value of \($0.name) again. The address changed." }
            } else if !isEdit {
                out += headers.filter { ($0.value ?? "").isEmpty }.map { "Add a value for \($0.name)." }
            }
        case "stdio" where keepsStoredProgram(original):
            out += hostProblems(draft.allowedDomains)
        case "stdio":
            // The phone never holds a saved program, so an edit types its command again. Arguments and variables
            // that were not touched are left out, and the gateway keeps them. Changed allowed hosts need every
            // secret again, because a secret must not reach a new host (FR-95).
            let command = (draft.command ?? "").trimmingCharacters(in: .whitespaces)
            if command.isEmpty {
                out.append("Type the program's path or command.")
            } else if command.contains("\n") {
                out.append("The program must be one line.")
            }
            let hostsChanged = isEdit && Set(draft.allowedDomains) != Set((original?.allowedDomains ?? []).map { $0.lowercased() })
            if hostsChanged, draft.args == nil {
                out.append("Type the arguments again. The allowed hosts changed.")
            }
            if (draft.args ?? []).contains(where: { $0.contains("\n") }) {
                out.append("Each argument must be one line.")
            }
            let env = draft.env ?? []
            out += pairProblems(env, list: "variable")
            for pair in env where (pair.value ?? "").isEmpty {
                if hostsChanged {
                    out.append("Type the value of \(pair.name) again. The allowed hosts changed.")
                } else if !(original?.envNames.contains(pair.name) ?? false) {
                    out.append("Add a value for \(pair.name).")
                }
            }
            out += hostProblems(draft.allowedDomains)
        default:
            out.append("Choose a web address or a program.")
        }
        return out
    }

    /// The address rule: https, or http to this Mac or loopback (D-019), with no password, query or fragment.
    static func urlProblems(_ text: String?) -> [String] {
        guard let text, let parts = URLComponents(string: text), let host = parts.host, !host.isEmpty else {
            return ["Type a web address that starts with https://."]
        }
        var out: [String] = []
        let loopback = ["localhost", "127.0.0.1", "[::1]", "::1"].contains(host.lowercased())
        if parts.scheme?.lowercased() == "https" {
            // ok
        } else if parts.scheme?.lowercased() == "http", loopback {
            // ok: loopback only (D-019)
        } else {
            out.append("Use an address that starts with https://.")
        }
        if parts.user != nil || parts.password != nil || (parts.query != nil) || parts.fragment != nil {
            out.append("The address cannot hold a password or a query. Send secrets in headers instead.")
        }
        return out
    }

    /// Each name must be one word, and no name may repeat.
    static func pairProblems(_ pairs: [GatewayMCPPair], list: String) -> [String] {
        var out: [String] = []
        var seen = Set<String>()
        for pair in pairs {
            let name = pair.name.trimmingCharacters(in: .whitespaces)
            if name.isEmpty || name.contains(where: { $0.isWhitespace }) {
                out.append("Each \(list) needs a name with no spaces.")
            } else if seen.contains(name.lowercased()) {
                out.append("The \(list) \(name) is listed twice.")
            }
            seen.insert(name.lowercased())
        }
        return out
    }

    /// Hosts a program may reach: plain host names, one per entry.
    static func hostProblems(_ hosts: [String]) -> [String] {
        let allowed = Set("abcdefghijklmnopqrstuvwxyz0123456789.-")
        return hosts.compactMap { host in
            let value = host.lowercased()
            guard !value.isEmpty, value.count <= 253, value.allSatisfy({ allowed.contains($0) }), !value.hasPrefix("."), !value.hasSuffix(".") else {
                return "\(host) is not a host name. Type one host per line, for example mail.example.com."
            }
            return nil
        }
    }

    /// The lines the person reads before Face ID: exactly what will be saved. Values are never shown; a secret
    /// is listed by name, with "new value" or "kept".
    static func summary(for draft: GatewayMCPEntryDraft, original: GatewayMCPServer?) -> [String] {
        var lines = ["Name: \(draft.name.trimmingCharacters(in: .whitespacesAndNewlines))"]
        if draft.transport == "http" {
            lines.append("Address: \(draft.url ?? "")")
        } else {
            lines.append("Program: \(draft.command ?? "")")
            if draft.args == nil, original != nil { lines.append("Arguments: kept as stored") }
            // One line each, so the person sees where one argument ends.
            for (index, argument) in (draft.args ?? []).enumerated() {
                lines.append("Argument \(index + 1): \(argument)")
            }
            lines.append(draft.allowedDomains.isEmpty ? "Allowed hosts: none" : "Allowed hosts: \(draft.allowedDomains.joined(separator: ", "))")
        }
        let headers = draft.headers ?? []
        if !headers.isEmpty {
            lines.append("Headers: " + headers.map { "\($0.name) (\(($0.value ?? "").isEmpty ? "kept as stored" : "new value"))" }.joined(separator: ", "))
        }
        let env = draft.env ?? []
        if draft.transport != "http", draft.env == nil, original != nil {
            lines.append("Variables: kept as stored")
        } else if !env.isEmpty {
            lines.append("Variables: " + env.map { "\($0.name) (\(($0.value ?? "").isEmpty ? "kept as stored" : "new value"))" }.joined(separator: ", "))
        }
        lines.append(draft.defaultEnabled ? "On by default: yes" : "On by default: no")
        if draft.transport != "http" { lines.append("Runs on the Mac, inside its sandbox.") }
        return lines
    }
}
