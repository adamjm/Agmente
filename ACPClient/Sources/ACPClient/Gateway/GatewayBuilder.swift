import Foundation
import ACP

// The builder (PLAN 25.2, D-165): an agent is written as files in the Agents project, then checked and imported by
// the gateway. Methods: `_acpcode/builder/prepare`, `list`, `check` and `import` (gateway/internal/server/builder*.go).
// Refusals keep the gateway's `data.reason` (`changed`, `signature_required`, `invalid`, ...), so the screen can act
// on it. Every value from the agent's folder is shown as text and never run here.

/// A builder refusal or failure. `reason` is the gateway's `data.reason` as sent, or nil.
public enum GatewayBuilderError: Error, Equatable, Sendable {
    case rpc(code: Int, message: String, reason: String?)
    case disconnected
    case invalidResponse(String)

    public var reason: String? {
        if case .rpc(_, _, let reason) = self { return reason }
        return nil
    }

    /// The text for a person.
    public var message: String {
        switch self {
        case .rpc(_, let message, _): return message
        case .disconnected: return "Not connected"
        case .invalidResponse(let what): return "Unexpected answer from the gateway (\(what))"
        }
    }
}

/// A new agent's folder and the first message for its session (`builder/prepare`).
public struct GatewayAgentPrepared: Equatable, Sendable {
    public let projectId: String
    public let path: String
    public let slug: String
    public let prompt: String
}

/// One agent folder in the Agents project (`builder/list`). `problemCount` is the number of problems the
/// gateway found in its last check of the folder.
public struct GatewayAgentFolder: Equatable, Sendable, Identifiable {
    public var id: String { slug }
    public let slug: String
    public let name: String
    public let problemCount: Int
    public let hash: String?
    public let importedVersion: Int?
    public let routineId: String?

    public init(slug: String, name: String, problemCount: Int, hash: String? = nil, importedVersion: Int? = nil, routineId: String? = nil) {
        self.slug = slug
        self.name = name
        self.problemCount = problemCount
        self.hash = hash
        self.importedVersion = importedVersion
        self.routineId = routineId
    }

    /// The state in words. `changedSinceImport` comes from a check, since the list does not compare hashes.
    public func stateText(changedSinceImport: Bool = false) -> String {
        if problemCount > 0 { return problemCount == 1 ? "1 problem" : "\(problemCount) problems" }
        if let importedVersion {
            return changedSinceImport ? "Changed since import" : "Imported as version \(importedVersion)"
        }
        return "Ready to import"
    }
}

public struct GatewayAgentFile: Equatable, Sendable {
    public let path: String
    public let bytes: Int
    /// The whole text, or nil for a file that is not text (it is shown by size and SHA-256 only).
    public let content: String?
    public let binary: Bool
    public let sha256: String?
}

public struct GatewayAgentTool: Equatable, Sendable {
    public let name: String
    public let command: String
    public let entry: String
    public let allowedDomains: [String]
}

public struct GatewayAgentServer: Equatable, Sendable {
    public let name: String
    public let id: String?
    public let found: Bool
    public let isTool: Bool
}

public struct GatewayAgentChanges: Equatable, Sendable {
    public let added: [String]
    public let removed: [String]
    public let changed: [String]

    public var isEmpty: Bool { added.isEmpty && removed.isEmpty && changed.isEmpty }
}

/// The whole folder as the gateway reads it now (`builder/check`). `hash` is what import must send back.
public struct GatewayAgentCheck: Equatable, Sendable {
    public let slug: String
    public let hash: String
    public let name: String
    public let description: String
    /// The schedule as the gateway stores it (`days`, `times`, or a `kind`). Read it with `GatewayScheduleWords`.
    public let schedule: ACP.Value?
    public let servers: [GatewayAgentServer]
    public let files: [GatewayAgentFile]
    public let tools: [GatewayAgentTool]
    public let problems: [String]
    public let changes: GatewayAgentChanges?

    /// Tool folders need the device signature to import (D-165).
    public var needsSignature: Bool { !tools.isEmpty }
}

/// A tool that import brought in: its name, and the id of its server in the gateway's MCP list (Off until the owner sets rules).
public struct GatewayImportedTool: Equatable, Sendable {
    public let name: String
    public let id: String
}

/// What import stored (`builder/import`).
public struct GatewayAgentImported: Equatable, Sendable {
    public let slug: String
    public let routineId: String
    public let version: Int
    public let hash: String
    public var tools: [GatewayImportedTool] = []
}

public extension GatewayClient {
    /// `_acpcode/builder/prepare`: makes the agent folder and returns the first message of its session. The
    /// session is not started here.
    func builderPrepare(goal: String, name: String? = nil, routineId: String? = nil) async throws -> GatewayAgentPrepared {
        var params: [String: ACP.Value] = ["goal": .string(goal)]
        if let name { params["name"] = .string(name) }
        if let routineId { params["routineId"] = .string(routineId) }
        let result = try await builderCall("_acpcode/builder/prepare", .object(params))
        return GatewayAgentPrepared(
            projectId: try builderString(result, "projectId"),
            path: try builderString(result, "path"),
            slug: try builderString(result, "slug"),
            prompt: try builderString(result, "prompt")
        )
    }

    /// `_acpcode/builder/list`: the agent folders in the Agents project.
    func builderList() async throws -> [GatewayAgentFolder] {
        let result = try await builderCall("_acpcode/builder/list", .object([:]))
        guard let rows = result["agents"]?.arrayValue else { throw GatewayBuilderError.invalidResponse("agents") }
        return try rows.map { row in
            GatewayAgentFolder(
                slug: try builderString(row, "slug"),
                name: row["name"]?.stringValue ?? "",
                problemCount: row["problemCount"]?.intValue ?? row["problems"]?.intValue ?? 0,
                hash: row["hash"]?.stringValue,
                importedVersion: row["importedVersion"]?.intValue,
                routineId: row["routineId"]?.stringValue
            )
        }
    }

    /// `_acpcode/builder/check`: the folder as it is now, with every text file in full.
    func builderCheck(slug: String) async throws -> GatewayAgentCheck {
        let result = try await builderCall("_acpcode/builder/check", .object(["slug": .string(slug)]))
        return try parseAgentCheck(result)
    }

    /// `_acpcode/builder/import`. `hash` must be the one the person reviewed. A tool folder needs `signature`.
    func builderImport(slug: String, hash: String, signature: GatewayDeviceApproval?) async throws -> GatewayAgentImported {
        var params: [String: ACP.Value] = ["slug": .string(slug), "hash": .string(hash)]
        if let signature { params["signature"] = signature.acpValue }
        let result = try await builderCall("_acpcode/builder/import", .object(params))
        return GatewayAgentImported(
            slug: try builderString(result, "slug"),
            routineId: try builderString(result, "routineId"),
            version: result["version"]?.intValue ?? 0,
            hash: result["hash"]?.stringValue ?? hash,
            tools: (result["tools"]?.arrayValue ?? []).compactMap { row in
                guard let name = row["name"]?.stringValue, let id = row["id"]?.stringValue else { return nil }
                return GatewayImportedTool(name: name, id: id)
            }
        )
    }

    private func builderCall(_ method: String, _ params: ACP.Value) async throws -> ACP.Value {
        do {
            return try await caller.gatewayCall(method: method, params: params)
        } catch let error as ACPServiceError {
            switch error {
            case .rpc(_, let rpc):
                throw GatewayBuilderError.rpc(code: rpc.code, message: rpc.message, reason: nil)
            case .rpcData(_, let rpc, let data):
                throw GatewayBuilderError.rpc(code: rpc.code, message: rpc.message, reason: data["reason"]?.stringValue)
            case .disconnected:
                throw GatewayBuilderError.disconnected
            case .unsupportedMessage:
                throw GatewayBuilderError.invalidResponse("unsupported message")
            }
        }
    }
}

private func builderString(_ value: ACP.Value, _ key: String) throws -> String {
    guard let text = value[key]?.stringValue, !text.isEmpty else {
        throw GatewayBuilderError.invalidResponse(key)
    }
    return text
}

func parseAgentCheck(_ value: ACP.Value) throws -> GatewayAgentCheck {
    let files = (value["files"]?.arrayValue ?? []).map { row in
        GatewayAgentFile(
            path: row["path"]?.stringValue ?? "",
            bytes: row["bytes"]?.intValue ?? 0,
            content: row["content"]?.stringValue,
            binary: row["binary"]?.boolValue == true,
            sha256: row["sha256"]?.stringValue
        )
    }
    let tools = (value["tools"]?.arrayValue ?? []).map { row in
        GatewayAgentTool(
            name: row["name"]?.stringValue ?? "",
            command: row["command"]?.stringValue ?? "",
            entry: row["entry"]?.stringValue ?? "",
            allowedDomains: (row["allowedDomains"]?.arrayValue ?? []).compactMap(\.stringValue)
        )
    }
    let servers = (value["servers"]?.arrayValue ?? []).map { row in
        GatewayAgentServer(
            name: row["name"]?.stringValue ?? "",
            id: row["id"]?.stringValue,
            found: row["found"]?.boolValue == true,
            isTool: row["tool"]?.boolValue == true
        )
    }
    var changes: GatewayAgentChanges?
    if let raw = value["changes"], raw.objectValue != nil {
        changes = GatewayAgentChanges(
            added: (raw["added"]?.arrayValue ?? []).compactMap(\.stringValue),
            removed: (raw["removed"]?.arrayValue ?? []).compactMap(\.stringValue),
            changed: (raw["changed"]?.arrayValue ?? []).compactMap(\.stringValue)
        )
    }
    return GatewayAgentCheck(
        slug: try builderString(value, "slug"),
        hash: try builderString(value, "hash"),
        name: value["name"]?.stringValue ?? "",
        description: value["description"]?.stringValue ?? "",
        schedule: value["schedule"],
        servers: servers,
        files: files,
        tools: tools,
        problems: (value["problems"]?.arrayValue ?? []).compactMap(\.stringValue),
        changes: changes
    )
}


public extension GatewayDeviceSignature {
    /// Signs one approval for a builder action (`agent_import`) or any other signed action. `contentSHA256` is the
    /// hash the gateway checks the signature against, so for an import it is the folder hash the person reviewed.
    /// Nil-free: a field outside its form throws `signature_invalid`, as the gateway would refuse it.
    static func approval(action: String, contentSHA256: String, gatewayID: String, device: String, nonce: String,
                         now: Date, signer: GatewayDeviceSigning) async throws -> GatewayDeviceApproval {
        let expires = Int(now.timeIntervalSince1970) + lifetimeSeconds
        guard let message = message(gatewayID: gatewayID, action: action, contentSHA256: contentSHA256,
                                    device: device, nonce: nonce, expires: expires) else {
            throw GatewayMCPAdminError.refused(code: -32602, message: "The approval is not in the expected form.", reason: "signature_invalid")
        }
        let der = try await signer.sign(message)
        return GatewayDeviceApproval(nonce: nonce, expires: expires, sig: der.base64EncodedString())
    }
}
