import Foundation

/// Text and accessibility labels for the Today rows (6.1). Pure functions, so the labels are tested directly.
/// Text from mail, calendar or the model is returned as-is and shown with `Text(verbatim:)`.
enum TodayRows {
    // MARK: Approvals

    static func approvalGlyph(kind: String) -> String {
        switch kind {
        case "email": return "envelope"
        case "calendar": return "calendar"
        case "task": return "checkmark.circle"
        default: return "tray"
        }
    }

    static func approvalKindWord(kind: String) -> String {
        switch kind {
        case "email", "calendar", "task": return kind
        default: return "request"
        }
    }

    /// "Needs approval, email, Reply to Priya Nair, She needs a call time by noon".
    static func approvalLabel(_ proposal: ProdProposal) -> String {
        var parts = ["Needs approval", approvalKindWord(kind: proposal.kind), proposal.title]
        if !proposal.summary.isEmpty { parts.append(proposal.summary) }
        return parts.joined(separator: ", ")
    }

    /// "Needs approval 3": the section heading with its count.
    static func approvalsHeading(count: Int) -> String {
        "Needs approval, \(count)"
    }

    // MARK: Events

    static func personList(_ people: [String]) -> String {
        switch people.count {
        case 0: return ""
        case 1: return people[0]
        case 2: return "\(people[0]) and \(people[1])"
        default: return people.dropLast().joined(separator: ", ") + " and " + (people.last ?? "")
        }
    }

    /// The line under an event's title: the gateway's detail, or the people if there is no detail.
    static func eventSecondLine(_ event: ProdEvent) -> String {
        if !event.detail.isEmpty { return event.detail }
        if !event.people.isEmpty { return "With \(personList(event.people))" }
        return ""
    }

    static func flagWord(_ flag: ProdFlag) -> String {
        switch flag {
        case .clash: return "clashes with another event"
        case .early: return "early start"
        case .noTimeSetAside: return "no time set aside"
        case .missingPreparation: return "missing preparation"
        }
    }

    /// "14:30, Design sync, with Lena and Marco, clashes with another event".
    static func eventLabel(_ event: ProdEvent) -> String {
        var parts = [event.isAllDay ? "All day" : ProdFormat.time(event.start), event.title]
        if !event.people.isEmpty { parts.append("with \(personList(event.people))") }
        if !event.detail.isEmpty { parts.append(event.detail) }
        if event.isTentative { parts.append("not set") }
        parts.append(contentsOf: event.flags.map(flagWord))
        if let note = event.assistantNote { parts.append(assistantNoteLabel(note)) }
        return parts.joined(separator: ", ")
    }

    // MARK: Tasks

    /// "Task, Prepare vendor questions, Best before 11:00". The note is the second line.
    static func taskLabel(_ task: ProdTask) -> String {
        var parts = ["Task", task.title]
        if let due = task.due, task.note.isEmpty { parts.append("due \(ProdFormat.time(due))") }
        if !task.note.isEmpty { parts.append(task.note) }
        if let note = task.assistantNote { parts.append(assistantNoteLabel(note)) }
        return parts.joined(separator: ", ")
    }

    /// The heading every assistant note carries, on screen and for VoiceOver.
    static let assistantNoteHeading = "Assistant's note"

    /// "Assistant's note, Bring the signed form". The text is the note as shown (hidden characters already marked).
    static func assistantNoteLabel(_ note: ProdAssistantNote) -> String {
        "\(assistantNoteHeading), \(note.text)"
    }

    static func taskDoneLabel(_ task: ProdTask) -> String {
        "Mark done, \(task.title)"
    }

    // MARK: Summaries and sources

    static func plural(_ count: Int, _ one: String, _ many: String) -> String {
        "\(count) \(count == 1 ? one : many)"
    }

    /// "3 events, 1 task": the counts of the day list.
    static func daySummary(events: Int, tasks: Int) -> String {
        "\(plural(events, "event", "events")), \(plural(tasks, "task", "tasks"))"
    }

    /// "Calendar didn't answer at 07:02".
    static func sourceErrorLine(_ error: ProdSourceError, checkedAt: Date) -> String {
        if error.isPending { return "\(error.source) is still being read. Pull to refresh." }
        return "\(error.source) didn't answer at \(ProdFormat.time(checkedAt))"
    }

    /// "Checked at 07:02", "Checked yesterday at 22:14", or "Checked Monday 5 January at 22:14".
    static func checkedLine(checkedAt: Date, now: Date, calendar: Calendar = ProdFormat.calendar) -> String {
        if checkedAt == .distantPast { return "Not checked yet" }
        let time = ProdFormat.time(checkedAt)
        if calendar.isDate(checkedAt, inSameDayAs: now) { return "Checked at \(time)" }
        if let yesterday = calendar.date(byAdding: .day, value: -1, to: now),
           calendar.isDate(checkedAt, inSameDayAs: yesterday) {
            return "Checked yesterday at \(time)"
        }
        return "Checked \(ProdFormat.day(checkedAt)) at \(time)"
    }
}

/// View data for one approval row.
struct TodayApprovalRow: Identifiable, Equatable {
    let id: String
    let glyph: String
    let title: String
    let summary: String
    let accessibilityLabel: String

    init(_ proposal: ProdProposal) {
        id = proposal.id
        glyph = TodayRows.approvalGlyph(kind: proposal.kind)
        title = proposal.title
        summary = proposal.summary
        accessibilityLabel = TodayRows.approvalLabel(proposal)
    }
}
