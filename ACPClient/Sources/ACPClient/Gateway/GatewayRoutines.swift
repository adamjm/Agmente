import Foundation
import ACP

// Routines of the productivity workspace (plan 14.3; D-143 to D-146; gateway/internal/server/routines.go). Every
// method needs the gateway's `productivity` block and the full token scope. Refusals come back as
// `GatewayProductivityError.rpc(code:message:reason:)` with the gateway's `data.reason` kept as sent (for example
// `stale_version`, `not_rehearsed`, `run_open`, `widens_rules`), so the screen can name the reason it was given.
//
// Strictness: an unknown value never widens anything. A narrowing value that is not `asks` is `off`; a run state
// that is not known is `unrecognised` and is never `done`; `enabled` is true only for the JSON boolean `true`.

/// A narrowing of one tool in a routine. The gateway never sends `runs` for a narrowing (it would widen the rule).
public enum GatewayRoutineNarrow: String, Equatable, Hashable, Sendable {
    case asks
    case off

    /// Any value that is not `asks` is `off`, the stricter reading.
    public init(wire: String) {
        self = GatewayRoutineNarrow(rawValue: wire) ?? .off
    }

    public var wire: String { rawValue }
}

/// The state of a routine run. Anything the app does not know is `unrecognised` and is never treated as `done`.
public enum GatewayRoutineRunState: Equatable, Hashable, Sendable {
    case running
    case done
    case failed
    case missed
    case skipped
    /// A state this app does not know, kept as sent.
    case unrecognised(String)

    public init(wire: String) {
        switch wire {
        case "running": self = .running
        case "done": self = .done
        case "failed": self = .failed
        case "missed": self = .missed
        case "skipped": self = .skipped
        default: self = .unrecognised(wire)
        }
    }
}

/// The days (1 = Monday ... 7 = Sunday, as the gateway sends them) and local times of a routine.
public struct GatewayRoutineSchedule: Equatable, Hashable, Sendable {
    public var days: [Int]
    public var times: [String]

    public init(days: [Int], times: [String]) {
        self.days = days
        self.times = times
    }
}

/// The run limits of a routine: how long an unanswered action waits, the run's time limit and the action cap.
public struct GatewayRoutineLimits: Equatable, Hashable, Sendable {
    public var expiryHours: Int
    public var runMinutes: Int
    public var maxActions: Int

    public init(expiryHours: Int, runMinutes: Int, maxActions: Int) {
        self.expiryHours = expiryHours
        self.runMinutes = runMinutes
        self.maxActions = maxActions
    }
}

/// One run of a routine, as the routine's list and the run call show it.
public struct GatewayRoutineRun: Equatable, Sendable {
    public let id: String
    public let state: GatewayRoutineRunState
    public let trigger: String
    public let started: String
    public let ended: String?
    public let errorCode: String?
    public let sessionId: String?

    public init(
        id: String, state: GatewayRoutineRunState, trigger: String, started: String,
        ended: String?, errorCode: String?, sessionId: String?
    ) {
        self.id = id
        self.state = state
        self.trigger = trigger
        self.started = started
        self.ended = ended
        self.errorCode = errorCode
        self.sessionId = sessionId
    }
}

/// A routine as the gateway shows it. `enabled` is true only when the gateway said so. The gateway sends a version
/// number for the definition and one for the last rehearsal; turning a routine on needs them to be equal.
public struct GatewayRoutine: Equatable, Sendable {
    public let id: String
    public let name: String
    public let enabled: Bool
    /// `owner`, `edited`, `rules_changed`, or nil when the routine is not paused. Kept as sent.
    public let pausedReason: String?
    public let schedule: GatewayRoutineSchedule
    public let timezone: String
    /// RFC 3339, only when the routine is enabled.
    public let nextRun: String?
    public let currentVersion: Int
    public let rehearsedVersion: Int
    public let rehearsed: Bool
    public let serverIds: [String]
    public let narrow: [String: GatewayRoutineNarrow]
    public let limits: GatewayRoutineLimits
    public let created: String
    public let updated: String
    public let lastRuns: [GatewayRoutineRun]
    /// The error code of the last run when it failed, or `schedule_invalid`. Nil when there is none.
    public let problem: String?

    /// True when the current version has been rehearsed, which the gateway requires before a routine can be turned on.
    public var canTurnOn: Bool {
        rehearsedVersion == currentVersion
    }

    public init(
        id: String, name: String, enabled: Bool, pausedReason: String?, schedule: GatewayRoutineSchedule,
        timezone: String, nextRun: String?, currentVersion: Int, rehearsedVersion: Int, rehearsed: Bool,
        serverIds: [String], narrow: [String: GatewayRoutineNarrow], limits: GatewayRoutineLimits,
        created: String, updated: String, lastRuns: [GatewayRoutineRun], problem: String?
    ) {
        self.id = id
        self.name = name
        self.enabled = enabled
        self.pausedReason = pausedReason
        self.schedule = schedule
        self.timezone = timezone
        self.nextRun = nextRun
        self.currentVersion = currentVersion
        self.rehearsedVersion = rehearsedVersion
        self.rehearsed = rehearsed
        self.serverIds = serverIds
        self.narrow = narrow
        self.limits = limits
        self.created = created
        self.updated = updated
        self.lastRuns = lastRuns
        self.problem = problem
    }
}

/// One saved version of a routine's files.
public struct GatewayRoutineVersion: Equatable, Sendable {
    public let version: Int
    public let note: String
    public let created: String
    /// RFC 3339, only when this version has been rehearsed.
    public let rehearsedAt: String?

    public init(version: Int, note: String, created: String, rehearsedAt: String?) {
        self.version = version
        self.note = note
        self.created = created
        self.rehearsedAt = rehearsedAt
    }
}

/// `_acpcode/routines/get`: the routine, its files (`agent.md` and `SKILL.md` text), its versions and this week's
/// run counts.
public struct GatewayRoutineDetail: Equatable, Sendable {
    public let routine: GatewayRoutine
    public let agent: String
    public let skill: String
    public let versions: [GatewayRoutineVersion]
    public let weekDone: Int
    public let weekFailed: Int

    public init(routine: GatewayRoutine, agent: String, skill: String, versions: [GatewayRoutineVersion], weekDone: Int, weekFailed: Int) {
        self.routine = routine
        self.agent = agent
        self.skill = skill
        self.versions = versions
        self.weekDone = weekDone
        self.weekFailed = weekFailed
    }
}

/// A starting point for a new routine from `_acpcode/routines/templates`.
public struct GatewayRoutineTemplate: Equatable, Hashable, Sendable {
    public let id: String
    public let name: String
    public let detail: String

    public init(id: String, name: String, detail: String) {
        self.id = id
        self.name = name
        self.detail = detail
    }
}

/// The answer of `_acpcode/routines/run`: the run, the proposals it stored, and whether it ended at its time limit.
public struct GatewayRoutineRunResult: Equatable, Sendable {
    public let run: GatewayRoutineRun
    public let proposals: [GatewayProposal]
    public let stopped: Bool

    public init(run: GatewayRoutineRun, proposals: [GatewayProposal], stopped: Bool) {
        self.run = run
        self.proposals = proposals
        self.stopped = stopped
    }
}

/// What a draft is made from. The gateway takes exactly one of the two.
public enum GatewayRoutineDraft: Equatable, Sendable {
    case template(String)
    case description(String)
}

extension GatewayWorkspace {
    /// `_acpcode/routines/list`, oldest first.
    public func routines() async throws -> [GatewayRoutine] {
        let result = try await call("_acpcode/routines/list", .object([:]))
        guard let rows = result["routines"]?.arrayValue else { throw GatewayProductivityError.invalidResponse("routines") }
        return try rows.map(parseRoutine)
    }

    /// `_acpcode/routines/get`. `version` reads a stored version of the files; without it, the current one.
    public func routine(id: String, version: Int? = nil) async throws -> GatewayRoutineDetail {
        var params: [String: ACP.Value] = ["id": .string(id)]
        if let version { params["version"] = .int(version) }
        let result = try await call("_acpcode/routines/get", .object(params))
        let routine = try parseRoutine(try requireObject(result, "routine"))
        let files = result["files"]
        let versions = (result["versions"]?.arrayValue ?? []).map { row in
            GatewayRoutineVersion(
                version: row["version"]?.intValue ?? 0,
                note: row["note"]?.stringValue ?? "",
                created: row["created"]?.stringValue ?? "",
                rehearsedAt: row["rehearsedAt"]?.stringValue
            )
        }
        let week = result["weekRuns"]
        return GatewayRoutineDetail(
            routine: routine,
            agent: files?["agent"]?.stringValue ?? "",
            skill: files?["skill"]?.stringValue ?? "",
            versions: versions,
            weekDone: week?["done"]?.intValue ?? 0,
            weekFailed: week?["failed"]?.intValue ?? 0
        )
    }

    /// `_acpcode/routines/templates`.
    public func routineTemplates() async throws -> [GatewayRoutineTemplate] {
        let result = try await call("_acpcode/routines/templates", .object([:]))
        guard let rows = result["templates"]?.arrayValue else { throw GatewayProductivityError.invalidResponse("templates") }
        return rows.map { row in
            GatewayRoutineTemplate(
                id: row["id"]?.stringValue ?? "",
                name: row["name"]?.stringValue ?? "",
                detail: row["detail"]?.stringValue ?? ""
            )
        }
    }

    /// `_acpcode/routines/save` for a new routine. The result is disabled, at version 1. Optional values that are
    /// nil are not sent, so the gateway uses its defaults.
    public func createRoutine(
        name: String,
        schedule: GatewayRoutineSchedule,
        agent: String,
        skill: String,
        serverIds: [String]? = nil,
        narrow: [String: GatewayRoutineNarrow]? = nil,
        limits: GatewayRoutineLimits? = nil
    ) async throws -> GatewayRoutine {
        var params: [String: ACP.Value] = [
            "name": .string(name),
            "schedule": scheduleValue(schedule),
            "agent": .string(agent),
            "skill": .string(skill),
        ]
        addOptionals(&params, serverIds: serverIds, narrow: narrow, limits: limits)
        let result = try await call("_acpcode/routines/save", .object(params))
        return try parseRoutine(try requireObject(result, "routine"))
    }

    /// `_acpcode/routines/save` for an edit. `currentVersion` must be the version the person read; otherwise the
    /// gateway refuses with `stale_version`. A change to anything the run uses pauses the routine until rehearsed.
    public func saveRoutine(
        id: String,
        currentVersion: Int,
        name: String? = nil,
        schedule: GatewayRoutineSchedule? = nil,
        agent: String? = nil,
        skill: String? = nil,
        serverIds: [String]? = nil,
        narrow: [String: GatewayRoutineNarrow]? = nil,
        limits: GatewayRoutineLimits? = nil
    ) async throws -> GatewayRoutine {
        var params: [String: ACP.Value] = ["id": .string(id), "currentVersion": .int(currentVersion)]
        if let name { params["name"] = .string(name) }
        if let schedule { params["schedule"] = scheduleValue(schedule) }
        if let agent { params["agent"] = .string(agent) }
        if let skill { params["skill"] = .string(skill) }
        addOptionals(&params, serverIds: serverIds, narrow: narrow, limits: limits)
        let result = try await call("_acpcode/routines/save", .object(params))
        return try parseRoutine(try requireObject(result, "routine"))
    }

    /// `_acpcode/routines/setEnabled`. Turning a routine on needs its current version rehearsed (`not_rehearsed`).
    public func setRoutineEnabled(id: String, enabled: Bool) async throws -> GatewayRoutine {
        let result = try await call(
            "_acpcode/routines/setEnabled",
            .object(["id": .string(id), "enabled": .bool(enabled)])
        )
        return try parseRoutine(try requireObject(result, "routine"))
    }

    /// `_acpcode/routines/rehearse`: runs the current version as a rehearsal and returns the run id.
    public func rehearseRoutine(id: String) async throws -> String {
        let result = try await call("_acpcode/routines/rehearse", .object(["id": .string(id)]))
        return try requireString(result, "runId", what: "runId")
    }

    /// `_acpcode/routines/runNow`: a run of the current version, which must be rehearsed. Returns the run id.
    public func runRoutineNow(id: String) async throws -> String {
        let result = try await call("_acpcode/routines/runNow", .object(["id": .string(id)]))
        return try requireString(result, "runId", what: "runId")
    }

    /// `_acpcode/routines/run`: one run with the proposals it stored.
    public func routineRun(runId: String) async throws -> GatewayRoutineRunResult {
        let result = try await call("_acpcode/routines/run", .object(["runId": .string(runId)]))
        let run = try parseRun(try requireObject(result, "run"))
        let proposals = try (result["proposals"]?.arrayValue ?? []).map(GatewayProposal.init(gatewayValue:))
        return GatewayRoutineRunResult(run: run, proposals: proposals, stopped: result["stopped"]?.boolValue ?? false)
    }

    /// `_acpcode/routines/delete`. Refused with `run_open` while a run is open.
    public func deleteRoutine(id: String) async throws {
        _ = try await call("_acpcode/routines/delete", .object(["id": .string(id)]))
    }

    /// `_acpcode/routines/draft`: a disabled routine from a template or from a plain description.
    public func draftRoutine(_ source: GatewayRoutineDraft) async throws -> GatewayRoutine {
        let params: [String: ACP.Value]
        switch source {
        case .template(let id): params = ["templateId": .string(id)]
        case .description(let text): params = ["description": .string(text)]
        }
        let result = try await call("_acpcode/routines/draft", .object(params))
        return try parseRoutine(try requireObject(result, "routine"))
    }
}

/// The state of a model-drafted routine (`_acpcode/routines/draftStart`, `draftStatus`, `draftCancel`).
/// `none` means the gateway holds no draft to show. An unknown state reads as `failed`, never as `done`.
public enum GatewayDraftState: Equatable, Hashable, Sendable {
    case running
    case done
    case failed
    case cancelled
    case none

    public init(wire: String) {
        switch wire {
        case "running": self = .running
        case "done": self = .done
        case "cancelled": self = .cancelled
        case "none": self = .none
        default: self = .failed
        }
    }
}

/// What a model draft is made from. The gateway takes exactly one of the two.
public enum GatewayDraftSource: Equatable, Sendable {
    case description(String)
    case session(String)
}

/// One answer of the draft calls. `draftId` is nil only for `state: none`. `routineId` is set when the draft is `done`;
/// `reason` is the gateway's fixed reason when a draft `failed`.
public struct GatewayRoutineDraftStatus: Equatable, Sendable {
    public let draftId: String?
    public let state: GatewayDraftState
    public let routineId: String?
    public let reason: String?

    public init(draftId: String?, state: GatewayDraftState, routineId: String?, reason: String?) {
        self.draftId = draftId
        self.state = state
        self.routineId = routineId
        self.reason = reason
    }
}

extension GatewayWorkspace {
    /// `_acpcode/routines/draftStart`: starts a disabled routine drafted by a model, with the chosen servers (`serverIds`,
    /// nil sends none). It answers at once with `running`; the caller polls `draftStatus`.
    public func draftStart(_ source: GatewayDraftSource, serverIds: [String]?) async throws -> GatewayRoutineDraftStatus {
        var params: [String: ACP.Value]
        switch source {
        case .description(let text): params = ["description": .string(text)]
        case .session(let id): params = ["sessionId": .string(id)]
        }
        if let serverIds { params["serverIds"] = .array(serverIds.map { .string($0) }) }
        return try parseDraftStatus(try await call("_acpcode/routines/draftStart", .object(params)))
    }

    /// `_acpcode/routines/draftStatus`. With no id, the gateway answers for the latest draft, or `none`.
    public func draftStatus(draftId: String? = nil) async throws -> GatewayRoutineDraftStatus {
        var params: [String: ACP.Value] = [:]
        if let draftId { params["draftId"] = .string(draftId) }
        return try parseDraftStatus(try await call("_acpcode/routines/draftStatus", .object(params)))
    }

    /// `_acpcode/routines/draftCancel`. A draft already saved as a routine stays `done`.
    public func draftCancel(draftId: String) async throws -> GatewayRoutineDraftStatus {
        try parseDraftStatus(try await call("_acpcode/routines/draftCancel", .object(["draftId": .string(draftId)])))
    }
}

/// Reads a draft answer. A missing state is an invalid response; any state other than `none` needs a draft id.
private func parseDraftStatus(_ value: ACP.Value) throws -> GatewayRoutineDraftStatus {
    guard let wire = value["state"]?.stringValue else { throw GatewayProductivityError.invalidResponse("state") }
    let state = GatewayDraftState(wire: wire)
    let draftId = value["draftId"]?.stringValue
    if state != .none, draftId == nil { throw GatewayProductivityError.invalidResponse("draftId") }
    return GatewayRoutineDraftStatus(
        draftId: draftId,
        state: state,
        routineId: value["routineId"]?.stringValue,
        reason: value["reason"]?.stringValue
    )
}

// MARK: - Reading and writing routine values

private func scheduleValue(_ schedule: GatewayRoutineSchedule) -> ACP.Value {
    .object([
        "days": .array(schedule.days.map { .int($0) }),
        "times": .array(schedule.times.map { .string($0) }),
    ])
}

private func limitsValue(_ limits: GatewayRoutineLimits) -> ACP.Value {
    .object([
        "expiryHours": .int(limits.expiryHours),
        "runMinutes": .int(limits.runMinutes),
        "maxActions": .int(limits.maxActions),
    ])
}

private func addOptionals(
    _ params: inout [String: ACP.Value],
    serverIds: [String]?,
    narrow: [String: GatewayRoutineNarrow]?,
    limits: GatewayRoutineLimits?
) {
    if let serverIds { params["serverIds"] = .array(serverIds.map { .string($0) }) }
    if let narrow { params["narrow"] = .object(narrow.mapValues { ACP.Value.string($0.wire) }) }
    if let limits { params["limits"] = limitsValue(limits) }
}

/// Reads one routine view. A missing required member is an invalid response; unknown members are ignored.
private func parseRoutine(_ value: ACP.Value) throws -> GatewayRoutine {
    let schedule = try requireObject(value, "schedule")
    let limits = try requireObject(value, "limits")
    let narrowValues = value["narrow"]?.objectValue ?? [:]
    let narrow = narrowValues.mapValues { GatewayRoutineNarrow(wire: $0.stringValue ?? "") }
    let lastRuns = try (value["lastRuns"]?.arrayValue ?? []).map(parseRun)
    return GatewayRoutine(
        id: try requireString(value, "id", what: "routine"),
        name: value["name"]?.stringValue ?? "",
        enabled: value["enabled"]?.boolValue == true,
        pausedReason: value["pausedReason"]?.stringValue,
        schedule: GatewayRoutineSchedule(
            days: (schedule["days"]?.arrayValue ?? []).compactMap(\.intValue),
            times: (schedule["times"]?.arrayValue ?? []).compactMap(\.stringValue)
        ),
        timezone: value["timezone"]?.stringValue ?? "",
        nextRun: value["nextRun"]?.stringValue,
        currentVersion: try requireInt(value, "currentVersion", what: "routine"),
        rehearsedVersion: value["rehearsedVersion"]?.intValue ?? 0,
        rehearsed: value["rehearsed"]?.boolValue == true,
        serverIds: (value["serverIds"]?.arrayValue ?? []).compactMap(\.stringValue),
        narrow: narrow,
        limits: GatewayRoutineLimits(
            expiryHours: try requireInt(limits, "expiryHours", what: "limits"),
            runMinutes: try requireInt(limits, "runMinutes", what: "limits"),
            maxActions: try requireInt(limits, "maxActions", what: "limits")
        ),
        created: value["created"]?.stringValue ?? "",
        updated: value["updated"]?.stringValue ?? "",
        lastRuns: lastRuns,
        problem: value["problem"]?.stringValue
    )
}

/// Reads one run row. The id is required; a missing state is `unrecognised`, never `done`.
private func parseRun(_ value: ACP.Value) throws -> GatewayRoutineRun {
    GatewayRoutineRun(
        id: try requireString(value, "id", what: "run"),
        state: GatewayRoutineRunState(wire: value["state"]?.stringValue ?? ""),
        trigger: value["trigger"]?.stringValue ?? "",
        started: value["started"]?.stringValue ?? "",
        ended: value["ended"]?.stringValue,
        errorCode: value["errorCode"]?.stringValue,
        sessionId: value["sessionId"]?.stringValue
    )
}
