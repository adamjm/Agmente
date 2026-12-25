import Foundation
import ACPClient

struct JSONRPCFormatter {
    static func idString(_ id: JSONRPCID) -> String {
        switch id {
        case .string(let value): return value
        case .int(let value): return String(value)
        }
    }

    static func compact(_ value: any Encodable, encoder: JSONEncoder) -> String {
        let data = (try? encoder.encode(AnyEncodable(value))) ?? Data()
        return compact(data: data)
    }

    static func compact(_ value: JSONValue, encoder: JSONEncoder) -> String {
        compact(data: (try? encoder.encode(value)) ?? Data())
    }

    static func compact(_ object: [String: JSONValue], encoder: JSONEncoder) -> String {
        compact(.object(object), encoder: encoder)
    }

    static func compact(data: Data) -> String {
        guard
            let json = try? JSONSerialization.jsonObject(with: data),
            let truncated = truncateBase64InJSON(json),
            let compact = try? JSONSerialization.data(withJSONObject: truncated),
            let string = String(data: compact, encoding: .utf8)
        else { return String(decoding: data, as: UTF8.self) }
        return string
    }

    private static func truncateBase64InJSON(_ json: Any) -> Any? {
        if let string = json as? String {
            if string.count > 128, string.allSatisfy({ $0.isLetter || $0.isNumber || $0 == "+" || $0 == "/" || $0 == "=" }) {
                return String(string.prefix(64)) + "…(truncated base64)"
            }
            return string
        }
        if let dict = json as? [String: Any] {
            var result: [String: Any] = [:]
            for (key, value) in dict {
                // A file's bytes (files/read, files/upload) are never logged, however short (FR-86).
                if key == "contentBase64", let text = value as? String {
                    result[key] = "…(file content not logged, \(text.utf8.count) characters)"
                    continue
                }
                // The phone's own MCP servers in a session request: names and values of headers and variables.
                if key == "headers" || key == "env", let pairs = value as? [Any], !pairs.isEmpty {
                    result[key] = "…(\(pairs.count) not logged)"
                    continue
                }
                // An MCP server entry holds header values and environment values, typed by the person (D-163).
                if key == "entry", let text = value as? String {
                    result[key] = "…(MCP entry not logged, \(text.utf8.count) characters)"
                    continue
                }
                result[key] = truncateBase64InJSON(value)
            }
            return result
        }
        if let array = json as? [Any] {
            return array.map { truncateBase64InJSON($0) ?? $0 }
        }
        return json
    }
}

private struct AnyEncodable: Encodable {
    let value: any Encodable

    init(_ value: any Encodable) {
        self.value = value
    }

    func encode(to encoder: Encoder) throws {
        try value.encode(to: encoder)
    }
}