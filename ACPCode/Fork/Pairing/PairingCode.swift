import Foundation

/// A pairing code from the gateway's `pair` command: `acpcode-pair:2?u=<url>&s=<secret>&n=<name>` (stage 3 of
/// the simplification plan, D-177, FR-104, D-041).
///
/// The code is read only from the app's own scanner or its paste field. A link that opens the app never
/// reaches this parser (`DeepLink.isPairingCodeLink`). The parser is strict: version 2 only, exactly the keys
/// `u`, `s` and `n` (each at most once), one percent-decoding, a `wss://` address with no path, user, query or
/// fragment, a secret of the gateway's format, and a name of 1 to 64 bytes with no control or format
/// characters. A version 1 code is refused with a sentence that asks for a newer gateway. Anything else is
/// refused with one plain sentence.
///
/// The secret is good for one pairing only. It is never part of a description, a message or a log line.
struct PairingCode: Equatable, CustomStringConvertible {
    static let scheme = "acpcode-pair"
    /// The whole code, after trimming, may be this long in bytes at most.
    static let maxBytes = 2048
    /// The gateway makes 32 random bytes and encodes them as unpadded base64url: 43 characters.
    static let secretLength = 43
    static let maxNameBytes = 64

    /// The address as the Address field holds it: `host` or `host:port`, with no scheme.
    let host: String
    /// The one-time secret. It is sent as the Bearer token of the pairing socket, and nowhere else.
    let secret: String
    let name: String?

    /// Says which server it is, never the secret.
    var description: String { "pairing code for \(host)" }

    static func parse(_ text: String) -> Result<PairingCode, PairingCodeError> {
        guard text.utf8.count <= maxBytes else { return .failure(.tooLong) }
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.utf8.count <= maxBytes else { return .failure(.tooLong) }

        let prefix = scheme + ":"
        guard trimmed.lowercased().hasPrefix(prefix) else { return .failure(.notPairingCode) }
        let rest = String(trimmed.dropFirst(prefix.count))
        guard rest.hasPrefix("2?") else {
            // Version 1 codes carried the token the old way. Their gateway must be updated first.
            if rest.hasPrefix("1?") { return .failure(.gatewayTooOld) }
            // A digit run followed by "?" is a version this app does not read. Anything else is not a code.
            let digits = rest.prefix { $0.isASCII && $0.isNumber }
            let isOtherVersion = !digits.isEmpty && rest.dropFirst(digits.count).hasPrefix("?")
            return .failure(isOtherVersion ? .unsupportedVersion : .notPairingCode)
        }

        // Keys are split from the raw text first, so a percent-encoded "&" or "=" inside a value cannot
        // be read as a separator.
        var values: [String: String] = [:]
        for part in rest.dropFirst(2).split(separator: "&", omittingEmptySubsequences: false) {
            let pair = part.split(separator: "=", maxSplits: 1, omittingEmptySubsequences: false)
            guard pair.count == 2, ["u", "s", "n"].contains(String(pair[0])), values[String(pair[0])] == nil,
                  !pair[1].isEmpty
            else { return .failure(.badFields) }
            // One percent-decoding. A malformed escape or bytes that are not UTF-8 make the code unreadable.
            guard let decoded = String(pair[1]).removingPercentEncoding else { return .failure(.badFields) }
            values[String(pair[0])] = decoded
        }
        guard let rawAddress = values["u"], let secret = values["s"] else { return .failure(.badFields) }

        let host: String
        switch parseAddress(rawAddress) {
        case .success(let value): host = value
        case .failure(let error): return .failure(error)
        }
        guard isValidSecret(secret) else { return .failure(.badSecret) }

        var name: String?
        if let rawName = values["n"] {
            guard isValidName(rawName) else { return .failure(.badName) }
            name = rawName
        }
        return .success(PairingCode(host: host, secret: secret, name: name))
    }

    /// `wss://host[:port]` with an optional `/`. Returns `host[:port]`.
    private static func parseAddress(_ raw: String) -> Result<String, PairingCodeError> {
        guard raw.hasPrefix("wss://") else { return .failure(.badAddress) }
        var authority = String(raw.dropFirst("wss://".count))
        if let slash = authority.firstIndex(of: "/") {
            guard authority[slash...] == "/" else { return .failure(.badAddress) }
            authority = String(authority[..<slash])
        }
        var hostPart = Substring(authority)
        var port: Substring?
        if let colon = authority.lastIndex(of: ":") {
            hostPart = authority[..<colon]
            port = authority[authority.index(after: colon)...]
        }
        guard isValidHostName(hostPart) else { return .failure(.badAddress) }
        if let port {
            guard !port.isEmpty, port.allSatisfy({ $0.isASCII && $0.isNumber }), let number = Int(port),
                  (1...65535).contains(number)
            else { return .failure(.badAddress) }
        }
        return .success(authority)
    }

    private static func isValidHostName(_ host: Substring) -> Bool {
        guard !host.isEmpty, host.count <= 253, !host.hasPrefix("."), !host.hasSuffix("."),
              !host.hasPrefix("-"), !host.hasSuffix("-"), !host.contains("..")
        else { return false }
        return host.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-" || $0 == ".") }
    }

    /// 43 characters of the base64url alphabet, which is 32 random bytes with no padding.
    static func isValidSecret(_ secret: String) -> Bool {
        secret.utf8.count == secretLength && secret.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-" || $0 == "_") }
    }

    /// 1 to 64 bytes, and no control, format, line or paragraph separator character. Bidirectional
    /// overrides and isolates are format characters, so they are refused too.
    static func isValidName(_ name: String) -> Bool {
        guard !name.isEmpty, name.utf8.count <= maxNameBytes else { return false }
        return name.unicodeScalars.allSatisfy { scalar in
            switch scalar.properties.generalCategory {
            case .control, .format, .lineSeparator, .paragraphSeparator: return false
            default: return true
            }
        }
    }
}

/// Why a pairing code was refused. The message is one plain sentence and never holds the code.
enum PairingCodeError: Error, Equatable {
    case tooLong
    case notPairingCode
    case gatewayTooOld
    case unsupportedVersion
    case badFields
    case badAddress
    case badSecret
    case badName

    var message: String {
        switch self {
        case .tooLong: return "This code is too long to be a pairing code."
        case .notPairingCode: return "This is not an ACP Code pairing code."
        case .gatewayTooOld: return "This pairing code needs a newer gateway: update the gateway, then run pair again on your Mac."
        case .unsupportedVersion: return "This pairing code needs a newer version of ACP Code."
        case .badFields: return "This pairing code is damaged or incomplete."
        case .badAddress: return "The address in this pairing code is not a secure address this app can use."
        case .badSecret: return "The secret in this pairing code is not valid."
        case .badName: return "The name in this pairing code is not valid."
        }
    }
}
