import Foundation
import ACP

// The productivity workspace's gateway calls (plan 11.2, 12.7; D-138 to D-149). Every method here needs the
// gateway's `productivity` block and the full token scope; without the block the gateway answers -32601 and the
// app shows `GatewayProductivityError.notAvailable`.
//
// The calls go through `GatewayWorkspace`, not `GatewayClient`: `GatewayClient` keeps only the message of a
// JSON-RPC error, and these methods need `data.reason`. The gateway's `data` is read here by the connection the
// app already holds.

/// A refusal or failure of a productivity call. `from(code:message:data:)` maps the gateway's `data.reason` to a
/// case; anything not listed stays `.rpc` with its code, message and reason, so nothing is lost.
public enum GatewayProductivityError: Error, Equatable, Sendable {
    /// -32601: the gateway has no productivity block.
    case notAvailable
    /// -32003: the token is not full scope (an intent or connector token).
    case notFullScope
    /// -32001 `stale_revision`: the rules changed since they were read. `current` is the gateway's revision, if sent.
    case staleRevision(current: Int?)
    /// `send_cannot_run`: a send tool cannot be set to runs.
    case sendCannotRun
    /// `needs_reason`: a tool was set to allow with no reason (it only reads, or it can be undone).
    case needsReason
    /// `review_required`: a `runs` or `asks` rule was sent without the `reviewedHash` the owner was shown.
    case reviewRequired
    /// `changed`: the tool changed since the owner read it, or the reviewed hash is not the current one.
    case changed
    case unknownTool
    case unknownServer
    case unknownProposal
    /// `invalid_args`: the arguments do not match the tool's input schema.
    case invalidArguments
    /// `already_decided`: the proposal already has a decision.
    case alreadyDecided
    /// `expired`: the proposal is past its expiry.
    case expired
    /// Any other JSON-RPC refusal, with its code, message and `data.reason` when the gateway sent one.
    case rpc(code: Int, message: String, reason: String?)
    /// `-32001` `too_soon`: planning was asked for again within a minute. Nothing was started.
    case tooSoon
    /// `-32015`: the session was made, but its prompt was not accepted. `sessionId` is the session to open.
    case promptNotSent(sessionId: String)
    /// The connection is closed.
    case disconnected
    /// The answer was not in the documented shape.
    case invalidResponse(String)

    /// Maps a gateway refusal to a case. `data` is the JSON-RPC `data` member, if any.
    static func from(code: Int, message: String, data: ACP.Value?) -> GatewayProductivityError {
        let reason = data?["reason"]?.stringValue
        if code == -32601 { return .notAvailable }
        if code == -32003 { return .notFullScope }
        if code == -32015, let sessionId = data?["sessionId"]?.stringValue, !sessionId.isEmpty {
            return .promptNotSent(sessionId: sessionId)
        }
        switch reason {
        case "stale_revision": return .staleRevision(current: data?["revision"]?.intValue)
        case "send_cannot_run": return .sendCannotRun
        case "needs_reason": return .needsReason
        case "changed": return .changed
        case "review_required": return .reviewRequired
        case "unknown_tool": return .unknownTool
        case "unknown_server": return .unknownServer
        case "unknown_proposal": return .unknownProposal
        case "invalid_args": return .invalidArguments
        case "already_decided": return .alreadyDecided
        case "expired": return .expired
        default: return .rpc(code: code, message: message, reason: reason)
        }
    }

    /// The text for a person. The gateway's own message is kept for the refusals it explains.
    public var message: String {
        switch self {
        case .notAvailable: return "This gateway has no productivity workspace."
        case .notFullScope: return "This connection may not change the workspace."
        case .staleRevision: return "The tool rules changed since they were read. Reload and try again."
        case .sendCannotRun: return "A tool that sends can only ask, never run."
        case .needsReason: return "Say whether the tool only reads, or whether what it does can be undone."
        case .changed: return "The tool changed since it was read. Review it again."
        case .reviewRequired: return "Review the tool before it can run or ask."
        case .unknownTool: return "That tool is no longer on the server."
        case .unknownServer: return "That MCP server is no longer on the gateway."
        case .unknownProposal: return "That proposal no longer exists."
        case .invalidArguments: return "The arguments do not match the tool."
        case .alreadyDecided: return "This proposal was already decided."
        case .expired: return "This proposal has expired."
        case .tooSoon: return "Planning was asked for too recently. Try again in a minute."
        case .promptNotSent: return "The session opened, but its prompt was not sent. Nothing was planned."
        case .rpc(_, let message, _): return message
        case .disconnected: return "Not connected"
        case .invalidResponse(let what): return "Unexpected answer from the gateway (\(what))"
        }
    }
}

/// The productivity calls over one connection. It takes the same `GatewayCalling` connection as `GatewayClient`.
public struct GatewayWorkspace: Sendable {
    private let caller: any GatewayCalling

    public init(_ caller: any GatewayCalling) {
        self.caller = caller
    }

    /// Sends a prompt to a workspace session (`_acpcode/sessions/prompt`). Returns once the agent has it. Throws `GatewayError`.
    public func sendPrompt(sessionId: String, text: String) async throws {
        _ = try await GatewayClient(caller).sendPrompt(sessionId: sessionId, prompt: text)
    }

    /// One JSON-RPC call. A refusal keeps its `data`, so the reason can be mapped.
    func call(_ method: String, _ params: ACP.Value) async throws -> ACP.Value {
        do {
            return try await caller.gatewayCall(method: method, params: params)
        } catch let error as ACPServiceError {
            switch error {
            case .rpc(_, let rpc):
                throw GatewayProductivityError.from(code: rpc.code, message: rpc.message, data: nil)
            case .rpcData(_, let rpc, let data):
                throw GatewayProductivityError.from(code: rpc.code, message: rpc.message, data: data)
            case .disconnected:
                throw GatewayProductivityError.disconnected
            case .unsupportedMessage:
                throw GatewayProductivityError.invalidResponse("unsupported message")
            }
        }
    }
}

extension GatewayWorkspace {
    /// `_acpcode/productivity/plan {serverId, itemId}`: starts a workspace session that plans time for one task.
    /// Returns the new session's id. `-32015` carries the id of the session that was made without its prompt.
    public func planTask(serverId: String, itemId: String) async throws -> String {
        do {
            let result = try await call("_acpcode/productivity/plan", .object([
                "serverId": .string(serverId),
                "itemId": .string(itemId),
            ]))
            return try requireString(result, "sessionId", what: "plan")
        } catch GatewayProductivityError.rpc(_, _, let reason) where reason == "too_soon" {
            throw GatewayProductivityError.tooSoon
        }
    }
}

/// The workspace's info for the home screen (`_acpcode/productivity/info`).
public struct GatewayProductivityInfo: Equatable, Sendable {
    public let workspaceProjectId: String
    public let workspacePath: String
    public let runner: String
    public let shellRunner: String
    public let timezone: String
    /// `["09:00", "18:00"]` as the gateway sends them.
    public let workingHours: [String]
    /// Open approvals of the workspace plus pending proposals.
    public let approvals: Int
    /// Always 0 until the task source exists.
    public let openTasks: Int
    /// Routines whose latest run failed.
    public let failedRoutines: Int
    /// Which server is used for tasks and for calendar. Nil on a gateway that predates `sources`.
    public let sources: GatewayAgendaSources?

    public init(
        workspaceProjectId: String, workspacePath: String, runner: String, shellRunner: String, timezone: String,
        workingHours: [String], approvals: Int, openTasks: Int, failedRoutines: Int, sources: GatewayAgendaSources? = nil
    ) {
        self.sources = sources
        self.workspaceProjectId = workspaceProjectId
        self.workspacePath = workspacePath
        self.runner = runner
        self.shellRunner = shellRunner
        self.timezone = timezone
        self.workingHours = workingHours
        self.approvals = approvals
        self.openTasks = openTasks
        self.failedRoutines = failedRoutines
    }
}

extension GatewayWorkspace {
    /// `_acpcode/productivity/info`.
    public func info() async throws -> GatewayProductivityInfo {
        let result = try await call("_acpcode/productivity/info", .object([:]))
        let workspace = try requireObject(result, "workspace")
        let counts = try requireObject(result, "counts")
        return GatewayProductivityInfo(
            workspaceProjectId: try requireString(workspace, "projectId", what: "workspace"),
            workspacePath: try requireString(workspace, "path", what: "workspace"),
            runner: result["runner"]?.stringValue ?? "",
            shellRunner: result["shellRunner"]?.stringValue ?? "",
            timezone: result["timezone"]?.stringValue ?? "",
            workingHours: (result["workingHours"]?.arrayValue ?? []).compactMap(\.stringValue),
            approvals: counts["approvals"]?.intValue ?? 0,
            openTasks: counts["openTasks"]?.intValue ?? 0,
            failedRoutines: counts["failedRoutines"]?.intValue ?? 0,
            sources: GatewayAgendaSources(gatewayValue: result["sources"])
        )
    }
}

// MARK: - Shared JSON reading

/// Reads a required object member. A missing or non-object value is an invalid response.
func requireObject(_ value: ACP.Value, _ key: String) throws -> ACP.Value {
    guard let member = value[key], member.objectValue != nil else {
        throw GatewayProductivityError.invalidResponse(key)
    }
    return member
}

/// Reads a required string member.
func requireString(_ value: ACP.Value, _ key: String, what: String) throws -> String {
    guard let text = value[key]?.stringValue else {
        throw GatewayProductivityError.invalidResponse(what)
    }
    return text
}

/// Reads a required integer member.
func requireInt(_ value: ACP.Value, _ key: String, what: String) throws -> Int {
    guard let number = value[key]?.intValue else {
        throw GatewayProductivityError.invalidResponse(what)
    }
    return number
}
