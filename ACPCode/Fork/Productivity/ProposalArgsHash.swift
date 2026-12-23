import CryptoKit
import Foundation
import ACP

/// The gateway's argument hash (gateway/internal/proposals/canonical.go), computed from what this phone decoded.
/// Object keys are sorted by their bytes, there is no whitespace, strings are escaped as Go's encoding/json
/// escapes them, and each number is written in its shortest form. The gateway hashes the number's original text,
/// so a number this phone rounded or rewrote gives a different hash.
enum ProposalArgsHash {
    static func hash(_ args: ACP.Value) -> String {
        var out = ""
        write(args, into: &out)
        return SHA256.hash(data: Data(out.utf8)).map { String(format: "%02x", $0) }.joined()
    }

    static func containsNumber(_ value: ACP.Value) -> Bool {
        switch value {
        case .int, .double: return true
        case .array(let items): return items.contains(where: containsNumber)
        case .object(let object): return object.values.contains(where: containsNumber)
        default: return false
        }
    }

    private static func write(_ value: ACP.Value, into out: inout String) {
        switch value {
        case .null: out += "null"
        case .bool(let flag): out += flag ? "true" : "false"
        case .int(let number): out += String(number)
        case .double(let number): out += String(number)
        case .string(let text): write(string: text, into: &out)
        case .array(let items):
            out += "["
            for (index, item) in items.enumerated() {
                if index > 0 { out += "," }
                write(item, into: &out)
            }
            out += "]"
        case .object(let object):
            out += "{"
            let keys = object.keys.sorted { $0.utf8.lexicographicallyPrecedes($1.utf8) }
            for (index, key) in keys.enumerated() {
                if index > 0 { out += "," }
                write(string: key, into: &out)
                out += ":"
                write(object[key] ?? .null, into: &out)
            }
            out += "}"
        }
    }

    private static func write(string: String, into out: inout String) {
        out += "\""
        for scalar in string.unicodeScalars {
            switch scalar {
            case "\"": out += "\\\""
            case "\\": out += "\\\\"
            case "\n": out += "\\n"
            case "\r": out += "\\r"
            case "\t": out += "\\t"
            case "\u{08}": out += "\\b"
            case "\u{0C}": out += "\\f"
            default:
                if scalar.value < 0x20 || "<>&\u{2028}\u{2029}".unicodeScalars.contains(scalar) {
                    out += String(format: "\\u%04x", scalar.value)
                } else {
                    out.unicodeScalars.append(scalar)
                }
            }
        }
        out += "\""
    }
}
