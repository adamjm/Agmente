import Foundation
import ACP

// Which server the gateway reads for calendar events and for tasks, and the calls that set it (simplify-build-plan
// section 6, D-180). The app never writes a mapping itself: the gateway proposes one from a read tool the owner has set
// to Allow, shows a sample, and stores it only after the owner signs the exact mapping text with this iPhone's key.
//
// The mapping travels as the exact text the gateway proposed. It is signed and sent as that text, never parsed and
// written again, so the signature covers the bytes the owner saw.

/// The two kinds of source a server can be used for.
public enum GatewaySourceKind: String, Equatable, Hashable, Sendable {
    case tasks
    case events

    /// The word on the wire.
    public var wire: String { rawValue }
}

/// The gateway's own task list. It has this server id, which no MCP server can have, so a task from it is never
/// mistaken for a server's task.
public let gatewayOwnListServerId = "gateway"

/// Which server is used for each kind. A nil id means the gateway does not read that kind from a server: for tasks the
/// gateway's own list is used, for calendar there is no calendar.
public struct GatewayAgendaSources: Equatable, Sendable {
    public let tasksServerId: String?
    public let eventsServerId: String?

    public init(tasksServerId: String?, eventsServerId: String?) {
        self.tasksServerId = tasksServerId
        self.eventsServerId = eventsServerId
    }

    /// Reads `productivity/info` `sources`. Nil when the member is absent (an older gateway).
    init?(gatewayValue value: ACP.Value?) {
        guard let object = value, object.objectValue != nil else { return nil }
        self.init(
            tasksServerId: object["tasks"]?.stringValue.flatMap { $0.isEmpty ? nil : $0 },
            eventsServerId: object["events"]?.stringValue.flatMap { $0.isEmpty ? nil : $0 }
        )
    }
}

/// One row of a proposal's sample: a title and, when the tool gave one, a start or a due date. The text came from a
/// server, so it is shown as plain text only.
public struct GatewaySourceSample: Equatable, Sendable {
    public let title: String
    public let start: String?
    public let due: String?

    public init(title: String, start: String?, due: String?) {
        self.title = title
        self.start = start
        self.due = due
    }
}

/// What the gateway would read from a server for one kind (`productivity/source/propose`). It stores nothing. The
/// `mappingText` is the exact text the gateway would store, and `mappingHash` is its SHA-256.
public struct GatewaySourceProposal: Equatable, Sendable {
    /// The read tool the gateway chose, by name.
    public let tool: String
    /// True when the tool is not set to Allow yet. Nothing was read, and the owner must allow it first.
    public let needsAllow: Bool
    public let mappingText: String
    public let mappingHash: String
    /// At most five rows, from the tool's answer.
    public let sample: [GatewaySourceSample]
    /// Why the mapping is not right, in plain words. Any problem blocks the use.
    public let problems: [String]
    /// The server can also add a task there.
    public let writesTaskAdd: Bool
    /// The server can also finish a task there.
    public let writesTaskDone: Bool

    public init(tool: String, needsAllow: Bool, mappingText: String, mappingHash: String, sample: [GatewaySourceSample],
                problems: [String], writesTaskAdd: Bool, writesTaskDone: Bool) {
        self.tool = tool
        self.needsAllow = needsAllow
        self.mappingText = mappingText
        self.mappingHash = mappingHash
        self.sample = sample
        self.problems = problems
        self.writesTaskAdd = writesTaskAdd
        self.writesTaskDone = writesTaskDone
    }

    /// Reads the answer. A proposal that is not `needsAllow` must carry its mapping and hash.
    init(gatewayValue value: ACP.Value) throws {
        let tool = try requireString(value, "tool", what: "source")
        let needsAllow = value["needsAllow"]?.boolValue ?? false
        let text = value["mapping"]?.stringValue ?? ""
        let hash = value["mappingHash"]?.stringValue ?? ""
        if !needsAllow, text.isEmpty || hash.isEmpty {
            throw GatewayProductivityError.invalidResponse("mapping")
        }
        let rows = (value["sample"]?.arrayValue ?? []).prefix(5).compactMap { row -> GatewaySourceSample? in
            guard let title = row["title"]?.stringValue else { return nil }
            return GatewaySourceSample(title: title, start: row["start"]?.stringValue, due: row["due"]?.stringValue)
        }
        let writes = value["writes"]
        self.init(
            tool: tool,
            needsAllow: needsAllow,
            mappingText: text,
            mappingHash: hash,
            sample: rows,
            problems: (value["problems"]?.arrayValue ?? []).compactMap(\.stringValue),
            writesTaskAdd: writes?["task_add"]?.boolValue ?? false,
            writesTaskDone: writes?["task_done"]?.boolValue ?? false
        )
    }
}

extension GatewayDeviceSignature {
    /// The action name of a signed source change (`source_set`). The gateway checks the same name.
    public static let actionSourceSet = "source_set"

    /// What a `source_set` signature covers: the server, the kind and the mapping, each on its own line, so a signature
    /// for one server or kind fits no other (D-180).
    static func sourceSetContent(serverId: String, kind: GatewaySourceKind, mapping: String) -> String {
        "\(serverId)\n\(kind.wire)\n\(mapping)"
    }
}

extension GatewayWorkspace {
    /// `_acpcode/productivity/source/propose {serverId, kind, tool?}`. The gateway picks a reading tool by its name and
    /// schema when `tool` is nil; it reads only a tool the owner set to Allow. Nothing is stored.
    public func proposeSource(serverId: String, kind: GatewaySourceKind, tool: String? = nil) async throws -> GatewaySourceProposal {
        var params: [String: ACP.Value] = ["serverId": .string(serverId), "kind": .string(kind.wire)]
        if let tool { params["tool"] = .string(tool) }
        let result = try await call("_acpcode/productivity/source/propose", .object(params))
        return try GatewaySourceProposal(gatewayValue: result)
    }

    /// `_acpcode/productivity/source/clear {serverId, kind}`. It only takes a server away, so it needs no signature.
    public func clearSource(serverId: String, kind: GatewaySourceKind) async throws {
        _ = try await call("_acpcode/productivity/source/clear", .object([
            "serverId": .string(serverId),
            "kind": .string(kind.wire),
        ]))
    }

    /// `_acpcode/productivity/act` with `task_undo`: reopens a task the gateway's own list finished. A server's task
    /// cannot be undone from the phone.
    public func undoTask(serverId: String, itemId: String) async throws -> GatewayAgendaTask {
        let result = try await call("_acpcode/productivity/act", .object([
            "action": .string("task_undo"),
            "serverId": .string(serverId),
            "itemId": .string(itemId),
        ]))
        guard let item = result["item"] else { throw GatewayProductivityError.invalidResponse("item") }
        return try GatewayAgendaTask(gatewayValue: item)
    }
}

public extension GatewayClient {
    /// `_acpcode/productivity/source/set {serverId, kind, mapping, signature}`. The signature covers the server, the
    /// kind and the exact `mappingText` the owner saw, with the action `source_set`. A proposal whose hash does not match its text is
    /// refused before anything is sent: the owner must propose again. Refusals are `GatewayMCPAdminError`, as for the
    /// other signed calls, so `reason` (for example `changed`) is kept.
    func setSource(serverId: String, kind: GatewaySourceKind, proposal: GatewaySourceProposal, gatewayID: String,
                   device: String, nonce: String, now: Date, signer: GatewayDeviceSigning) async throws {
        guard GatewayDeviceSignature.contentHash(proposal.mappingText) == proposal.mappingHash else {
            throw GatewayMCPAdminError.refused(code: -32602, message: "The mapping changed since it was shown.", reason: "changed")
        }
        let content = GatewayDeviceSignature.sourceSetContent(serverId: serverId, kind: kind, mapping: proposal.mappingText)
        let approval = try await approve(action: GatewayDeviceSignature.actionSourceSet, contentText: content,
                                         gatewayID: gatewayID, device: device, nonce: nonce, now: now, signer: signer)
        _ = try await adminCall("_acpcode/productivity/source/set", .object([
            "serverId": .string(serverId),
            "kind": .string(kind.wire),
            "mapping": .string(proposal.mappingText),
            "signature": approval.acpValue,
        ]))
    }
}
