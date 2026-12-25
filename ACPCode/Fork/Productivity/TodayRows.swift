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

    /// Shown in place of the argument preview when the arguments have not been read yet.
    static let argumentsNotLoaded = "Arguments are not loaded. Open it to see them."

    /// The real arguments, one per line, as "to: priya@example.com". Who receives it comes first, because the
    /// gateway's keys arrive sorted and "bcc, body, cc" would otherwise push "to" out of sight. Then other arguments
    /// up to three lines in all, then "and N more". Hidden characters are marked. A value with line breaks shows them as
    /// real lines, and its later lines are indented under the key, so a line of a value cannot pose as an argument of
    /// its own. The assistant's note is never used here.
    static func argumentPreview(_ proposal: ProdProposal) -> String {
        guard !proposal.arguments.isEmpty else { return argumentsNotLoaded }
        let recipients = proposal.arguments.filter { isRecipient($0.key) }
        let others = proposal.arguments.filter { !isRecipient($0.key) }
        let shownRecipients = recipients.prefix(previewRecipientLimit)
        let shownOthers = others.prefix(max(0, 3 - shownRecipients.count))
        var lines = shownRecipients.map { previewLine($0, limit: 300) } + shownOthers.map { previewLine($0, limit: 60) }
        let more = proposal.arguments.count - lines.count
        if more > 0 {
            let unseen = recipients.count - shownRecipients.count
            lines.append(unseen > 0 ? "and \(more) more, including \(unseen) recipients" : "and \(more) more")
        }
        return lines.joined(separator: "\n")
    }

    private static let previewRecipientLimit = 8
    private static let previewRecipientKeys: Set<String> = [
        "to", "cc", "bcc", "reply-to", "replyto", "recipient", "recipients", "invites", "invitees", "attendees", "guests",
    ]

    /// "to", "to[0]", "message.cc" and "attendees[1].email" all name someone who receives it.
    private static func isRecipient(_ key: String) -> Bool {
        key.lowercased().split(separator: ".").contains { part in
            previewRecipientKeys.contains(String(part.prefix { $0 != "[" }))
        }
    }

    private static func previewLine(_ argument: ProdProposal.Argument, limit: Int) -> String {
        let value = argument.value
        let cut = value.count > limit ? String(value.prefix(limit)) + "…" : value
        return "\(oneLine(argument.key)): \(valueLines(cut))"
    }

    /// A value over several lines, one per line of the preview. Each later line is indented four spaces under the
    /// key. Blank lines at the end are dropped. Hidden characters are still marked.
    static func valueLines(_ text: String) -> String {
        var lines = text.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline)
            .map { ProposalReviewModel.visible(String($0)) }
        while lines.count > 1, lines.last?.isEmpty == true { lines.removeLast() }
        return lines.joined(separator: "\n    ")
    }

    /// Untrusted text on one line, with hidden characters marked.
    static func oneLine(_ text: String) -> String {
        ProposalReviewModel.visible(text.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline)
            .joined(separator: " ⏎ "))
    }

    /// "Needs approval, email, Reply to Priya Nair, to: priya@example.com, body: Hi, Assistant's note: She needs a call time".
    static func approvalLabel(_ proposal: ProdProposal) -> String {
        var parts = ["Needs approval", approvalKindWord(kind: proposal.kind), proposal.title, argumentPreview(proposal)]
        if !proposal.summary.isEmpty { parts.append("\(assistantNoteHeading): \(ProposalReviewModel.visible(proposal.summary))") }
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
    /// The argument preview. Always the arguments, never the note.
    let preview: String
    /// The assistant's note, plain. Empty when there is none.
    let summary: String
    let accessibilityLabel: String

    init(_ proposal: ProdProposal) {
        id = proposal.id
        glyph = TodayRows.approvalGlyph(kind: proposal.kind)
        title = proposal.title
        preview = TodayRows.argumentPreview(proposal)
        summary = proposal.summary
        accessibilityLabel = TodayRows.approvalLabel(proposal)
    }
}
