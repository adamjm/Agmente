import Foundation
import ACP

// The agenda calls for Today, Upcoming and Tasks (plan 13.5 to 13.7; design docs/design/productivity-area-plan.md,
// sections 4.4, 5.2, 6.1, 6.2, 6.5). Wire contract: the gateway's `_acpcode/productivity/*` methods. Like the other
// productivity calls, they need the gateway's `productivity` block and the full token scope.
//
// Dates are kept as the gateway sends them. A timed value is RFC 3339 with an offset; an all-day value (and a
// day, such as `date`, `from`, `to`) is "YYYY-MM-DD" in the gateway's zone. The app decides how to show each one.
// A refusal keeps its `data.reason` in `GatewayProductivityError.rpc`: `too_soon` (refresh), `rule_off` and
// `no_mapping` (act).

/// One source (one MCP server with an events or tasks mapping) and whether its last read worked.
public struct GatewayAgendaSource: Equatable, Sendable {
    public let serverId: String
    public let name: String
    /// `events` or `tasks`.
    public let kind: String
    public let ok: Bool
    public let errorCode: String?
    public let fetchedAt: String?
    public let truncated: Bool

    public init(
        serverId: String,
        name: String,
        kind: String,
        ok: Bool,
        errorCode: String?,
        fetchedAt: String?,
        truncated: Bool
    ) {
        self.serverId = serverId
        self.name = name
        self.kind = kind
        self.ok = ok
        self.errorCode = errorCode
        self.fetchedAt = fetchedAt
        self.truncated = truncated
    }
}

/// A note the assistant wrote about one event or task during a routine run (`assistantNote` on the gateway's
/// agenda rows). The text is model output that mail can influence, so it is only ever shown as plain text, marked
/// as the assistant's.
public struct GatewayAssistantNote: Equatable, Sendable {
    public let text: String
    public let runId: String?
    /// RFC 3339, as the gateway sent it.
    public let created: String?

    public init(text: String, runId: String?, created: String?) {
        self.text = text
        self.runId = runId
        self.created = created
    }

    /// Reads the note. Nil unless the value is an object marked `by: "assistant"` with non-empty text: a note of any
    /// other origin is dropped, and the row it belongs to is still shown.
    init?(gatewayValue value: ACP.Value?) {
        guard let object = value?.objectValue,
              object["by"]?.stringValue == "assistant",
              let text = object["text"]?.stringValue, !text.isEmpty else { return nil }
        self.init(text: text, runId: object["runId"]?.stringValue, created: object["created"]?.stringValue)
    }
}

/// One calendar event from a mapped read.
public struct GatewayAgendaEvent: Equatable, Sendable {
    public let serverId: String
    public let id: String
    public let title: String
    public let start: String
    public let end: String
    public let allDay: Bool
    public let location: String?
    public let people: [String]
    public let video: String?
    /// Flags the gateway computed, such as `clash`, `early` or `no_time`.
    public let flags: [String]
    /// The assistant's note on this event, when a routine run wrote one.
    public let assistantNote: GatewayAssistantNote?
    /// The assistant's note that preparation is missing for this event (`missing_preparation` flag).
    public let missingPreparation: GatewayAssistantNote?

    public init(
        serverId: String,
        id: String,
        title: String,
        start: String,
        end: String,
        allDay: Bool,
        location: String?,
        people: [String],
        video: String?,
        flags: [String],
        assistantNote: GatewayAssistantNote? = nil,
        missingPreparation: GatewayAssistantNote? = nil
    ) {
        self.assistantNote = assistantNote
        self.missingPreparation = missingPreparation
        self.serverId = serverId
        self.id = id
        self.title = title
        self.start = start
        self.end = end
        self.allDay = allDay
        self.location = location
        self.people = people
        self.video = video
        self.flags = flags
    }
}

/// One task from a mapped read or a write the gateway made.
public struct GatewayAgendaTask: Equatable, Sendable {
    public let serverId: String
    public let id: String
    public let title: String
    public let due: String?
    public let dueAllDay: Bool
    public let note: String?
    public let origin: String?
    public let done: Bool
    public let doneAt: String?
    /// False when the server's rules do not allow completing the task from the phone.
    public let canComplete: Bool
    public let flags: [String]
    /// The assistant's note on this task, when a routine run wrote one.
    public let assistantNote: GatewayAssistantNote?
    /// The assistant's note that preparation is missing for this task (`missing_preparation` flag).
    public let missingPreparation: GatewayAssistantNote?

    public init(
        serverId: String,
        id: String,
        title: String,
        due: String?,
        dueAllDay: Bool,
        note: String?,
        origin: String?,
        done: Bool,
        doneAt: String?,
        canComplete: Bool,
        flags: [String],
        assistantNote: GatewayAssistantNote? = nil,
        missingPreparation: GatewayAssistantNote? = nil
    ) {
        self.assistantNote = assistantNote
        self.missingPreparation = missingPreparation
        self.serverId = serverId
        self.id = id
        self.title = title
        self.due = due
        self.dueAllDay = dueAllDay
        self.note = note
        self.origin = origin
        self.done = done
        self.doneAt = doneAt
        self.canComplete = canComplete
        self.flags = flags
    }
}

/// One entry of "Worth planning now" (design 6.17): a task the gateway says needs time or preparation. Only a task
/// can be planned (`_acpcode/productivity/plan`). The note is the assistant's, marked as such.
public struct GatewayPlanningItem: Equatable, Sendable {
    public enum Reason: String, Equatable, Sendable {
        case missingPreparation = "missing_preparation"
        case noTimeSetAside = "no_time_set_aside"
    }

    public let serverId: String
    public let itemId: String
    public let title: String
    /// A day ("YYYY-MM-DD") or an RFC 3339 instant, as the gateway sent it.
    public let due: String?
    public let reason: Reason
    public let assistantNote: GatewayAssistantNote?

    public init(serverId: String, itemId: String, title: String, due: String?, reason: Reason, assistantNote: GatewayAssistantNote?) {
        self.serverId = serverId
        self.itemId = itemId
        self.title = title
        self.due = due
        self.reason = reason
        self.assistantNote = assistantNote
    }

    /// Reads one entry. Nil for anything that is not a task with an id and a known reason.
    init?(gatewayValue value: ACP.Value) {
        guard value["kind"]?.stringValue == "task",
              let serverId = value["serverId"]?.stringValue, !serverId.isEmpty,
              let itemId = value["itemId"]?.stringValue, !itemId.isEmpty,
              let reasonText = value["reason"]?.stringValue,
              let reason = Reason(rawValue: reasonText) else { return nil }
        self.init(
            serverId: serverId,
            itemId: itemId,
            title: value["title"]?.stringValue ?? "",
            due: value["due"]?.stringValue,
            reason: reason,
            assistantNote: GatewayAssistantNote(gatewayValue: value["assistantNote"])
        )
    }
}

/// `_acpcode/productivity/today`: the Today screen's data.
public struct GatewayAgendaToday: Equatable, Sendable {
    public let date: String
    public let timezone: String
    public let configured: Bool
    public let canAddTask: Bool
    public let checkedAt: String?
    public let sources: [GatewayAgendaSource]
    public let proposals: [GatewayProposal]
    public let events: [GatewayAgendaEvent]
    public let tasks: [GatewayAgendaTask]
    /// The gateway's notes. Their shape is not fixed by the contract yet, so they are kept as sent.
    public let notes: [ACP.Value]

    public init(
        date: String,
        timezone: String,
        configured: Bool,
        canAddTask: Bool,
        checkedAt: String?,
        sources: [GatewayAgendaSource],
        proposals: [GatewayProposal],
        events: [GatewayAgendaEvent],
        tasks: [GatewayAgendaTask],
        notes: [ACP.Value]
    ) {
        self.date = date
        self.timezone = timezone
        self.configured = configured
        self.canAddTask = canAddTask
        self.checkedAt = checkedAt
        self.sources = sources
        self.proposals = proposals
        self.events = events
        self.tasks = tasks
        self.notes = notes
    }
}

/// One day of `_acpcode/productivity/upcoming`.
public struct GatewayAgendaDay: Equatable, Sendable {
    public let date: String
    public let events: [GatewayAgendaEvent]
    public let due: [GatewayAgendaTask]
    /// Names of the routines that are due on this day.
    public let routines: [String]
    /// Proposed items for the day, kept as sent (shape not fixed yet).
    public let proposed: [ACP.Value]
    public let flags: [String]

    public init(
        date: String,
        events: [GatewayAgendaEvent],
        due: [GatewayAgendaTask],
        routines: [String],
        proposed: [ACP.Value],
        flags: [String]
    ) {
        self.date = date
        self.events = events
        self.due = due
        self.routines = routines
        self.proposed = proposed
        self.flags = flags
    }
}

/// `_acpcode/productivity/upcoming`: the days from tomorrow on.
public struct GatewayAgendaUpcoming: Equatable, Sendable {
    public let from: String
    public let to: String
    public let timezone: String
    public let configured: Bool
    public let checkedAt: String?
    public let sources: [GatewayAgendaSource]
    public let days: [GatewayAgendaDay]
    /// Items worth planning now, kept as sent (shape not fixed yet).
    public let worthPlanning: [GatewayPlanningItem]

    public init(
        from: String,
        to: String,
        timezone: String,
        configured: Bool,
        checkedAt: String?,
        sources: [GatewayAgendaSource],
        days: [GatewayAgendaDay],
        worthPlanning: [GatewayPlanningItem]
    ) {
        self.from = from
        self.to = to
        self.timezone = timezone
        self.configured = configured
        self.checkedAt = checkedAt
        self.sources = sources
        self.days = days
        self.worthPlanning = worthPlanning
    }
}

/// One section of `_acpcode/productivity/tasks`: `today`, `week` or `later`.
public struct GatewayAgendaSection: Equatable, Sendable {
    public let id: String
    /// The number of tasks in the section, which can be more than `tasks` holds.
    public let total: Int
    public let tasks: [GatewayAgendaTask]

    public init(id: String, total: Int, tasks: [GatewayAgendaTask]) {
        self.id = id
        self.total = total
        self.tasks = tasks
    }
}

/// `_acpcode/productivity/tasks`: the open tasks, grouped.
public struct GatewayAgendaTasks: Equatable, Sendable {
    public let openCount: Int
    public let timezone: String
    public let configured: Bool
    public let canAddTask: Bool
    public let sources: [GatewayAgendaSource]
    public let sections: [GatewayAgendaSection]
    public let proposals: [GatewayProposal]

    public init(
        openCount: Int,
        timezone: String,
        configured: Bool,
        canAddTask: Bool,
        sources: [GatewayAgendaSource],
        sections: [GatewayAgendaSection],
        proposals: [GatewayProposal]
    ) {
        self.openCount = openCount
        self.timezone = timezone
        self.configured = configured
        self.canAddTask = canAddTask
        self.sources = sources
        self.sections = sections
        self.proposals = proposals
    }
}

/// `_acpcode/productivity/refresh`: when the sources were last read.
public struct GatewayAgendaRefresh: Equatable, Sendable {
    public let checkedAt: String
    public let sources: [GatewayAgendaSource]

    public init(checkedAt: String, sources: [GatewayAgendaSource]) {
        self.checkedAt = checkedAt
        self.sources = sources
    }
}

extension GatewayAgendaSource {
    init(gatewayValue value: ACP.Value) throws {
        self.init(
            serverId: try requireString(value, "serverId", what: "source"),
            name: value["name"]?.stringValue ?? "",
            kind: try requireString(value, "kind", what: "source"),
            ok: value["ok"]?.boolValue ?? false,
            errorCode: value["errorCode"]?.stringValue,
            fetchedAt: value["fetchedAt"]?.stringValue,
            truncated: value["truncated"]?.boolValue ?? false
        )
    }
}

extension GatewayAgendaEvent {
    init(gatewayValue value: ACP.Value) throws {
        self.init(
            serverId: try requireString(value, "serverId", what: "event"),
            id: try requireString(value, "id", what: "event"),
            title: try requireString(value, "title", what: "event"),
            start: try requireString(value, "start", what: "event"),
            end: try requireString(value, "end", what: "event"),
            allDay: value["allDay"]?.boolValue ?? false,
            location: value["location"]?.stringValue,
            people: (value["people"]?.arrayValue ?? []).compactMap(\.stringValue),
            video: value["video"]?.stringValue,
            flags: (value["flags"]?.arrayValue ?? []).compactMap(\.stringValue),
            assistantNote: GatewayAssistantNote(gatewayValue: value["assistantNote"]),
            missingPreparation: GatewayAssistantNote(gatewayValue: value["missingPreparation"])
        )
    }
}

extension GatewayAgendaTask {
    init(gatewayValue value: ACP.Value) throws {
        self.init(
            serverId: try requireString(value, "serverId", what: "task"),
            id: try requireString(value, "id", what: "task"),
            title: try requireString(value, "title", what: "task"),
            due: value["due"]?.stringValue,
            dueAllDay: value["dueAllDay"]?.boolValue ?? false,
            note: value["note"]?.stringValue,
            origin: value["origin"]?.stringValue,
            done: value["done"]?.boolValue ?? false,
            doneAt: value["doneAt"]?.stringValue,
            canComplete: value["canComplete"]?.boolValue ?? false,
            flags: (value["flags"]?.arrayValue ?? []).compactMap(\.stringValue),
            assistantNote: GatewayAssistantNote(gatewayValue: value["assistantNote"]),
            missingPreparation: GatewayAssistantNote(gatewayValue: value["missingPreparation"])
        )
    }
}

/// Reads a required array member, where each element is decoded by `decode`.
private func requireArray<T>(_ value: ACP.Value, _ key: String, what: String, _ decode: (ACP.Value) throws -> T) throws -> [T] {
    guard let rows = value[key]?.arrayValue else { throw GatewayProductivityError.invalidResponse(what) }
    return try rows.map(decode)
}

/// Reads a required boolean member.
private func requireBool(_ value: ACP.Value, _ key: String, what: String) throws -> Bool {
    guard let flag = value[key]?.boolValue else { throw GatewayProductivityError.invalidResponse(what) }
    return flag
}

extension GatewayWorkspace {
    /// `_acpcode/productivity/today`.
    public func agendaToday() async throws -> GatewayAgendaToday {
        let result = try await call("_acpcode/productivity/today", .object([:]))
        return GatewayAgendaToday(
            date: try requireString(result, "date", what: "today"),
            timezone: result["timezone"]?.stringValue ?? "",
            configured: try requireBool(result, "configured", what: "today"),
            canAddTask: result["canAddTask"]?.boolValue ?? false,
            checkedAt: result["checkedAt"]?.stringValue,
            sources: try requireArray(result, "sources", what: "today") { try GatewayAgendaSource(gatewayValue: $0) },
            proposals: try requireArray(result, "proposals", what: "today") { try GatewayProposal(gatewayValue: $0) },
            events: try requireArray(result, "events", what: "today") { try GatewayAgendaEvent(gatewayValue: $0) },
            tasks: try requireArray(result, "tasks", what: "today") { try GatewayAgendaTask(gatewayValue: $0) },
            notes: result["notes"]?.arrayValue ?? []
        )
    }

    /// `_acpcode/productivity/upcoming`. `days` is sent only when given, and is limited to 1 through 14 here.
    public func agendaUpcoming(days: Int? = nil) async throws -> GatewayAgendaUpcoming {
        var params: [String: ACP.Value] = [:]
        if let days { params["days"] = .int(min(14, max(1, days))) }
        let result = try await call("_acpcode/productivity/upcoming", .object(params))
        return GatewayAgendaUpcoming(
            from: try requireString(result, "from", what: "upcoming"),
            to: try requireString(result, "to", what: "upcoming"),
            timezone: result["timezone"]?.stringValue ?? "",
            configured: try requireBool(result, "configured", what: "upcoming"),
            checkedAt: result["checkedAt"]?.stringValue,
            sources: try requireArray(result, "sources", what: "upcoming") { try GatewayAgendaSource(gatewayValue: $0) },
            days: try requireArray(result, "days", what: "upcoming") { row in
                GatewayAgendaDay(
                    date: try requireString(row, "date", what: "day"),
                    events: try requireArray(row, "events", what: "day") { try GatewayAgendaEvent(gatewayValue: $0) },
                    due: try requireArray(row, "due", what: "day") { try GatewayAgendaTask(gatewayValue: $0) },
                    routines: (row["routines"]?.arrayValue ?? []).compactMap(\.stringValue),
                    proposed: row["proposed"]?.arrayValue ?? [],
                    flags: (row["flags"]?.arrayValue ?? []).compactMap(\.stringValue)
                )
            },
            worthPlanning: (result["worthPlanning"]?.arrayValue ?? []).compactMap(GatewayPlanningItem.init(gatewayValue:))
        )
    }

    /// `_acpcode/productivity/tasks`.
    public func agendaTasks() async throws -> GatewayAgendaTasks {
        let result = try await call("_acpcode/productivity/tasks", .object([:]))
        return GatewayAgendaTasks(
            openCount: try requireInt(result, "openCount", what: "tasks"),
            timezone: result["timezone"]?.stringValue ?? "",
            configured: try requireBool(result, "configured", what: "tasks"),
            canAddTask: result["canAddTask"]?.boolValue ?? false,
            sources: try requireArray(result, "sources", what: "tasks") { try GatewayAgendaSource(gatewayValue: $0) },
            sections: try requireArray(result, "sections", what: "tasks") { row in
                GatewayAgendaSection(
                    id: try requireString(row, "id", what: "section"),
                    total: try requireInt(row, "total", what: "section"),
                    tasks: try requireArray(row, "tasks", what: "section") { try GatewayAgendaTask(gatewayValue: $0) }
                )
            },
            proposals: try requireArray(result, "proposals", what: "tasks") { try GatewayProposal(gatewayValue: $0) }
        )
    }

    /// `_acpcode/productivity/refresh`. A second call within 30 s is refused with `reason` `too_soon`.
    public func agendaRefresh() async throws -> GatewayAgendaRefresh {
        let result = try await call("_acpcode/productivity/refresh", .object([:]))
        return GatewayAgendaRefresh(
            checkedAt: try requireString(result, "checkedAt", what: "refresh"),
            sources: try requireArray(result, "sources", what: "refresh") { try GatewayAgendaSource(gatewayValue: $0) }
        )
    }

    /// `_acpcode/productivity/act` with `task_add`. `clientId` is a UUID the caller keeps for a retry: the gateway
    /// makes one upstream call per `clientId`. `due` is "YYYY-MM-DD" or nil.
    public func addTask(title: String, due: String?, clientId: String) async throws -> GatewayAgendaTask {
        var params: [String: ACP.Value] = [
            "action": .string("task_add"),
            "title": .string(title),
            "clientId": .string(clientId),
        ]
        if let due { params["due"] = .string(due) }
        let result = try await call("_acpcode/productivity/act", .object(params))
        guard let item = result["item"] else { throw GatewayProductivityError.invalidResponse("item") }
        return try GatewayAgendaTask(gatewayValue: item)
    }

    /// `_acpcode/productivity/act` with `task_done`, for a task the gateway listed with `canComplete` true.
    public func completeTask(serverId: String, itemId: String) async throws -> GatewayAgendaTask {
        let params: ACP.Value = .object([
            "action": .string("task_done"),
            "serverId": .string(serverId),
            "itemId": .string(itemId),
        ])
        let result = try await call("_acpcode/productivity/act", params)
        guard let item = result["item"] else { throw GatewayProductivityError.invalidResponse("item") }
        return try GatewayAgendaTask(gatewayValue: item)
    }
}
