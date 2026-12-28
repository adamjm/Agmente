import Foundation
import ACPClient

/// Maps the gateway's agenda answers (`_acpcode/productivity/today`, `upcoming`, `tasks`) to the screen models.
/// Pure: no connection and no clock, so tests can feed it values directly. It is main-actor only because it reuses
/// `GatewayProductivityService.prodProposal`, which is.
///
/// Dates: a day ("YYYY-MM-DD") and an all-day value are midnight in the gateway's zone. A timed value is RFC 3339
/// with its offset. Both are kept as instants, so the screens show them in the gateway's zone (`ProdFormat`).
/// Ids are `serverId/itemId`, the same form `completeTask` and the task rows use.
@MainActor
enum GatewayAgendaMapping {
    static func zone(_ name: String) -> TimeZone {
        TimeZone(identifier: name) ?? .current
    }

    /// "YYYY-MM-DD" as midnight in `zone`.
    nonisolated static func day(_ text: String, zone: TimeZone) -> Date? {
        formatter("yyyy-MM-dd", zone).date(from: text)
    }

    /// A value the gateway sent for an event or a task: a day when all-day, else an instant.
    static func when(_ text: String, allDay: Bool, zone: TimeZone) -> Date? {
        if allDay, let date = day(text, zone: zone) { return date }
        if let instant = GatewayProductivityService.date(text) { return instant }
        return formatter("yyyy-MM-dd'T'HH:mm:ss", zone).date(from: text)
    }

    static func section(_ id: String) -> ProdTask.Section {
        switch id {
        case "today": return .today
        case "week": return .week
        default: return .later
        }
    }

    static func flag(_ text: String) -> ProdFlag? {
        switch text {
        case "clash": return .clash
        case "early": return .early
        case "no_time": return .noTimeSetAside
        case "missing_preparation": return .missingPreparation
        default: return nil
        }
    }

    static func event(_ value: GatewayAgendaEvent, zone: TimeZone) -> ProdEvent? {
        guard let start = when(value.start, allDay: value.allDay, zone: zone) else { return nil }
        let end = when(value.end, allDay: value.allDay, zone: zone)
            ?? start.addingTimeInterval(value.allDay ? 86_400 : 3_600)
        return ProdEvent(
            id: "\(value.serverId)/\(value.id)",
            title: value.title,
            start: start,
            end: max(end, start),
            detail: value.location ?? "",
            people: value.people,
            isAllDay: value.allDay,
            flags: value.flags.compactMap(flag),
            assistantNote: note(value.assistantNote),
            missingPreparation: note(value.missingPreparation)
        )
    }

    /// The longest note shown. The gateway keeps 200 characters; markers for hidden characters can lengthen it.
    static let noteLimit = 400

    /// The assistant's note as the screen shows it: one paragraph (so it cannot fake further lines of the screen),
    /// hidden characters marked the way the proposal review marks them, cut at `noteLimit`, and the time written.
    static func note(_ value: GatewayAssistantNote?) -> ProdAssistantNote? {
        guard let value else { return nil }
        let line = value.text.split { $0 == " " || $0 == "\n" || $0 == "\r" || $0 == "\t" || $0 == "\r\n" }
            .joined(separator: " ")
        var text = ProposalReviewModel.visible(line)
        guard !text.isEmpty else { return nil }
        if text.count > noteLimit { text = String(text.prefix(noteLimit)) + "…" }
        return ProdAssistantNote(text: text, created: value.created.flatMap { GatewayProductivityService.date($0) })
    }

    static func task(_ value: GatewayAgendaTask, section: ProdTask.Section, zone: TimeZone, now: Date) -> ProdTask {
        let due = value.due.flatMap { when($0, allDay: value.dueAllDay, zone: zone) }
        // A done task with no time still needs one, or the screens would show it as open.
        let sent = value.doneAt.flatMap { GatewayProductivityService.date($0) }
        let doneAt: Date? = value.done ? (sent ?? now) : nil
        return ProdTask(
            id: "\(value.serverId)/\(value.id)",
            title: value.title,
            note: value.note ?? "",
            due: due,
            origin: value.origin,
            doneAt: doneAt,
            section: section,
            flags: value.flags.compactMap(flag),
            canComplete: value.canComplete,
            doneTimeUnknown: value.done && sent == nil,
            assistantNote: note(value.assistantNote),
            missingPreparation: note(value.missingPreparation)
        )
    }

    /// "Worth planning now" in the gateway's order. An entry whose due value cannot be read keeps no date.
    static func planning(_ values: [GatewayPlanningItem], zone: TimeZone) -> [ProdPlanItem] {
        values.map { value in
            let due = value.due.flatMap { when($0, allDay: !$0.contains("T"), zone: zone) }
            let reason: ProdPlanItem.Reason = value.reason == .missingPreparation ? .missingPreparation : .noTimeSetAside
            return ProdPlanItem(serverId: value.serverId, itemId: value.itemId, title: value.title, due: due,
                                reason: reason, note: note(value.assistantNote))
        }
    }

    /// One line per kind that did not answer. The words name the kind; the server's name and the gateway's error text
    /// are never shown.
    static func sourceErrors(_ sources: [GatewayAgendaSource]) -> [ProdSourceError] {
        var out: [ProdSourceError] = []
        // Failures first, so a kind with one failed and one unread server reads as failed.
        let failed = sources.filter { !$0.ok }.sorted { $0.errorCode != "not_checked" && $1.errorCode == "not_checked" }
        for source in failed {
            let name = source.kind == "tasks" ? "Tasks" : "Calendar"
            guard !out.contains(where: { $0.source == name }) else { continue }
            let pending = source.errorCode == "not_checked"
            let message = pending ? "Still reading \(name.lowercased())." : "No answer from \(name.lowercased()). Try again later."
            out.append(ProdSourceError(source: name, message: message, isPending: pending))
        }
        return out
    }

    static func today(_ value: GatewayAgendaToday, now: Date) -> ProdToday {
        let zone = zone(value.timezone)
        return ProdToday(
            date: day(value.date, zone: zone) ?? now,
            checkedAt: value.checkedAt.flatMap { GatewayProductivityService.date($0) } ?? .distantPast,
            proposals: value.proposals.map(GatewayProductivityService.prodProposal),
            events: value.events.compactMap { event($0, zone: zone) }.sorted { $0.start < $1.start },
            tasks: value.tasks.map { task($0, section: .today, zone: zone, now: now) },
            errors: sourceErrors(value.sources).sorted { $0.source < $1.source },
            configured: value.configured,
            canAddTask: value.canAddTask,
            // A server used for calendar is listed even before its first read.
            calendarInUse: value.sources.contains { $0.kind == "events" }
        )
    }

    static func upcoming(_ value: GatewayAgendaUpcoming, now: Date) -> [ProdDay] {
        let zone = zone(value.timezone)
        return value.days.compactMap { row in
            guard let date = day(row.date, zone: zone) else { return nil }
            return ProdDay(
                date: date,
                events: row.events.compactMap { event($0, zone: zone) },
                due: row.due.map { task($0, section: .week, zone: zone, now: now) },
                routines: row.routines
            )
        }
    }

    static func tasks(_ value: GatewayAgendaTasks, now: Date) -> [ProdTask] {
        let zone = zone(value.timezone)
        let mapped = value.sections.flatMap { group in
            group.tasks.map { task($0, section: section(group.id), zone: zone, now: now) }
        }
        return namingSources(mapped, sources: value.sources)
    }

    /// Names each task's source when the answer holds both the gateway's own list and a server's tasks. With one kind
    /// only, no name is shown, because one list needs no label.
    static func namingSources(_ tasks: [ProdTask], sources: [GatewayAgendaSource]) -> [ProdTask] {
        let own = tasks.filter { AgendaSourceRules.isOwnTask($0.id) }.count
        guard own > 0, own < tasks.count else { return tasks }
        let names = Dictionary(sources.filter { $0.kind == "tasks" }.map { ($0.serverId, $0.name) },
                               uniquingKeysWith: { first, _ in first })
        return tasks.map { task in
            var named = task
            if AgendaSourceRules.isOwnTask(task.id) {
                named.sourceName = AgendaSourceRules.ownListName
            } else {
                let serverId = String(task.id.prefix { $0 != "/" })
                let name = names[serverId] ?? ""
                named.sourceName = name.isEmpty ? "Server" : name
            }
            return named
        }
    }

    private nonisolated static func formatter(_ format: String, _ zone: TimeZone) -> DateFormatter {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.calendar = Calendar(identifier: .gregorian)
        formatter.timeZone = zone
        formatter.dateFormat = format
        return formatter
    }
}
