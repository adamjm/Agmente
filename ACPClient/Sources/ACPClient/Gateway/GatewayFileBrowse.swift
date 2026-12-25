import Foundation
import ACP

// Reading project files and the files a session or run made, over the phone's own socket (FR-86, FR-87,
// D-166). Nothing here writes. Shapes come from the goals build plan, section 3. A value the phone does not
// understand is an error for that call, never a crash, and unknown fields are ignored.

/// A folder or a regular file in a project folder.
public enum GatewayFileKind: String, Codable, Equatable, Sendable {
    case dir
    case file
}

/// One entry of `_acpcode/files/list`. A secret entry (`hidden`) has no size.
public struct GatewayFileEntry: Codable, Equatable, Sendable, Identifiable {
    public let name: String
    public let kind: GatewayFileKind
    public let size: Int?
    /// RFC 3339, UTC, as the gateway sends it.
    public let modified: String?
    public let hidden: Bool?

    public var id: String { name }
    public var isHidden: Bool { hidden == true }
    public var modifiedDate: Date? { modified.flatMap { GatewayFileDates.parse($0) } }

    public init(name: String, kind: GatewayFileKind, size: Int?, modified: String?, hidden: Bool? = nil) {
        self.name = name
        self.kind = kind
        self.size = size
        self.modified = modified
        self.hidden = hidden
    }
}

/// One page of `_acpcode/files/list`: one folder, one level.
public struct GatewayFileListPage: Codable, Equatable, Sendable {
    public let path: String
    public let entries: [GatewayFileEntry]
    public let nextCursor: String?
    public let truncated: Bool?

    public init(path: String, entries: [GatewayFileEntry], nextCursor: String? = nil, truncated: Bool? = nil) {
        self.path = path
        self.entries = entries
        self.nextCursor = nextCursor
        self.truncated = truncated
    }
}

/// One chunk of `_acpcode/files/read`, with its bytes decoded.
public struct GatewayFileChunk: Equatable, Sendable {
    public let data: Data
    public let offset: Int
    /// The whole file's size in bytes.
    public let size: Int
    /// Opaque: changes when the file's identity, size or time changes.
    public let etag: String
    public let eof: Bool
    public let mime: String?
    public let modified: String?

    public init(data: Data, offset: Int, size: Int, etag: String, eof: Bool, mime: String?, modified: String?) {
        self.data = data
        self.offset = offset
        self.size = size
        self.etag = etag
        self.eof = eof
        self.mime = mime
        self.modified = modified
    }
}

/// The wire shape of a read chunk, before its base64 is decoded.
struct GatewayFileChunkWire: Codable, Equatable, Sendable {
    let contentBase64: String
    let offset: Int
    let size: Int
    let etag: String
    let eof: Bool
    let mime: String?
    let modified: String?
}

/// One file a session or a run made (FR-87, D-166): modified inside one of its turns.
public struct GatewayArtifact: Codable, Equatable, Sendable, Identifiable {
    public let path: String
    public let size: Int
    public let modified: String?
    public let turn: Int?

    public var id: String { path }
    public var modifiedDate: Date? { modified.flatMap { GatewayFileDates.parse($0) } }

    public init(path: String, size: Int, modified: String?, turn: Int?) {
        self.path = path
        self.size = size
        self.modified = modified
        self.turn = turn
    }
}

/// The result of `_acpcode/artifacts/list`, newest first.
public struct GatewayArtifactList: Codable, Equatable, Sendable {
    public let projectId: String
    public let artifacts: [GatewayArtifact]
    public let truncated: Bool?

    public init(projectId: String, artifacts: [GatewayArtifact], truncated: Bool? = nil) {
        self.projectId = projectId
        self.artifacts = artifacts
        self.truncated = truncated
    }
}

/// A read that the phone must answer differently from a plain refusal.
public enum GatewayFileError: Error, Equatable, Sendable {
    /// The file changed between two chunks (`-32001`, `reason: "changed"`). The caller starts again.
    case changed
}

/// The gateway's RFC 3339 dates for files. A text the parser does not know is nil, never a crash.
enum GatewayFileDates {
    static func parse(_ text: String) -> Date? {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = formatter.date(from: text) { return date }
        formatter.formatOptions = [.withInternetDateTime]
        return formatter.date(from: text)
    }
}

extension GatewayClient {
    /// `_acpcode/files/list`: one level of a project folder. `path` is "" for the root.
    public func listFiles(projectId: String, path: String = "", cursor: String? = nil) async throws -> GatewayFileListPage {
        var params: [String: ACP.Value] = ["projectId": .string(projectId), "path": .string(path)]
        if let cursor { params["cursor"] = .string(cursor) }
        let result = try await call("_acpcode/files/list", .object(params))
        return try decode(GatewayFileListPage.self, from: result, what: "files/list")
    }

    /// `_acpcode/files/read`: one chunk of a file. Pass the `etag` of the first chunk on later calls; a changed
    /// file throws `GatewayFileError.changed` instead of mixing two versions.
    public func readFile(
        projectId: String,
        path: String,
        offset: Int = 0,
        length: Int = GatewayFileRules.chunkBytes,
        etag: String? = nil
    ) async throws -> GatewayFileChunk {
        var params: [String: ACP.Value] = [
            "projectId": .string(projectId),
            "path": .string(path),
            "offset": .int(offset),
            "length": .int(length),
        ]
        if let etag { params["etag"] = .string(etag) }
        let result: ACP.Value
        do {
            result = try await callReturningData("_acpcode/files/read", .object(params))
        } catch ACPServiceError.rpcData(_, _, let data) where data["reason"]?.stringValue == "changed" {
            throw GatewayFileError.changed
        }
        let wire = try decode(GatewayFileChunkWire.self, from: result, what: "files/read")
        guard let data = Data(base64Encoded: wire.contentBase64) else {
            throw GatewayError.invalidResponse("files/read")
        }
        return GatewayFileChunk(
            data: data,
            offset: wire.offset,
            size: wire.size,
            etag: wire.etag,
            eof: wire.eof,
            mime: wire.mime,
            modified: wire.modified
        )
    }

    /// `_acpcode/artifacts/list` for a session, or for a routine run when `runId` is given.
    public func listArtifacts(sessionId: String? = nil, runId: String? = nil) async throws -> GatewayArtifactList {
        var params: [String: ACP.Value] = [:]
        if let sessionId { params["sessionId"] = .string(sessionId) }
        if let runId { params["runId"] = .string(runId) }
        let result = try await call("_acpcode/artifacts/list", .object(params))
        return try decode(GatewayArtifactList.self, from: result, what: "artifacts/list")
    }

    /// Like `call`, but keeps a refusal's data so `readFile` can read its `reason`.
    fileprivate func callReturningData(_ method: String, _ params: ACP.Value) async throws -> ACP.Value {
        do {
            return try await caller.gatewayCall(method: method, params: params)
        } catch let error as ACPServiceError {
            switch error {
            case .rpcData(_, _, let data) where data["reason"]?.stringValue == "changed":
                throw error
            default:
                throw mapped(error)
            }
        }
    }
}

/// Shared mapping of a service error to the gateway's error type (the same rules as `call`).
private func mapped(_ error: ACPServiceError) -> Error {
    switch error {
    case .rpc(_, let rpc): return GatewayError.rpc(code: rpc.code, message: rpc.message)
    case .rpcData(_, let rpc, _): return GatewayError.rpc(code: rpc.code, message: rpc.message)
    case .disconnected: return GatewayError.disconnected
    case .unsupportedMessage: return GatewayError.invalidResponse("unsupported message")
    }
}

/// Limits the phone uses for file reads (the gateway's own caps, goals build plan section 3).
public enum GatewayFileRules {
    /// The longest chunk the gateway sends in one call.
    public static let chunkBytes = 256 * 1024
    /// The largest file the app downloads. The gateway refuses a larger one with `too_large`.
    public static let maxDownloadBytes = 100 * 1024 * 1024
}
