#if DEBUG
import Foundation
import ACPClient

/// Made-up data in the shape of the wireframes. Nothing leaves the device.
@MainActor
final class SampleProductivityService: ProductivityService {
    private(set) var proposals: [ProdProposal]
    private(set) var taskList: [ProdTask]
    private(set) var serverList: [ProdServer]
    private(set) var routineList: [ProdRoutine]
    private var onForNewSessions: Set<String> = ["mail", "calendar"]
    private var fileStore: [String: ProdRoutineFiles] = [:]
    let now: Date
    private let calendar = Calendar.current

    init(now: Date = Date()) {
        self.now = now
        let cal = Calendar.current
        let start = cal.startOfDay(for: now)
        func at(_ day: Int, _ hour: Int, _ minute: Int = 0) -> Date {
            cal.date(byAdding: .minute, value: day * 1440 + hour * 60 + minute, to: start)!
        }
        proposals = [
            ProdProposal(id: "p1", kind: "email", title: "Reply to Priya Nair", summary: "She needs a call time by noon",
                         toolName: "send_message", verb: .sendReply,
                         arguments: [.init(key: "To", value: "priya.nair@example.com"),
                                     .init(key: "Subject", value: "Re: Call this week"),
                                     .init(key: "Body", value: "Hi Priya,\n\nThursday at 14:00 works for me. I'll send an invite.\n\nThanks")],
                         argsHash: "h1", whatRuns: "Mail: send 1 message. 1 recipient, no attachments. This exact text.",
                         expires: at(0, 19), source: .init(from: "Priya Nair", time: "Yesterday, 17:40", quote: "Could you let me know a time by noon tomorrow?")),
            ProdProposal(id: "p2", kind: "calendar", title: "Move Design sync to 15:00", summary: "It clashes with the dentist",
                         toolName: "update_event", verb: .moveEvent,
                         arguments: [.init(key: "Event", value: "Design sync"), .init(key: "New start", value: "15:00"), .init(key: "Invites", value: "Lena, Marco")],
                         argsHash: "h2", whatRuns: "Calendar: update 1 event. 2 people get a changed invite.", expires: at(0, 14)),
            ProdProposal(id: "p3", kind: "task", title: "Add 2 follow-up tasks", summary: "From yesterday's notes",
                         toolName: "create_task", verb: .addTasks,
                         arguments: [.init(key: "Task 1", value: "Send revised quote"), .init(key: "Task 2", value: "Book the room")],
                         argsHash: "h3", whatRuns: "Tasks: add 2 items.", expires: at(0, 19))
        ]
        taskList = [
            ProdTask(id: "t1", title: "Renew passport", note: "Best before 11:00", due: at(0, 11), section: .today),
            ProdTask(id: "t2", title: "Send expenses", due: at(0, 17), origin: "From mail", section: .today),
            ProdTask(id: "t3", title: "Water the plants", doneAt: at(0, 7, 12), section: .today),
            ProdTask(id: "t4", title: "Draft the quarterly note", due: at(3, 12), section: .week, flags: [.noTimeSetAside]),
            ProdTask(id: "t5", title: "Sort the garage", section: .later)
        ]
        // Sending and deleting tools can only ask (simplify 4.2); the others may be allowed.
        func tool(_ name: String, _ title: String, canAllow: Bool, _ rule: ProdRule, new: Bool = false) -> ProdTool {
            ProdTool(name: name, title: title, rule: rule, isNew: new, canAllow: canAllow)
        }
        serverList = [
            ProdServer(id: "mail", name: "Mail", tools: [
                tool("search_messages", "Search mail", canAllow: true, .runs), tool("get_message", "Read a message", canAllow: true, .runs),
                tool("list_folders", "List folders", canAllow: true, .runs), tool("create_draft", "Save a draft", canAllow: true, .asks),
                tool("send_message", "Send a message", canAllow: false, .asks), tool("delete_message", "Delete a message", canAllow: false, .off),
                tool("move_message", "Move a message", canAllow: true, .off), tool("mark_read", "Mark as read", canAllow: true, .off)],
                       usedByRoutines: ["Morning review", "Follow-up chaser"], signInHelp: "On your Mac, open Mail and sign in again."),
            ProdServer(id: "calendar", name: "Calendar", tools: [
                tool("list_events", "List events", canAllow: true, .runs), tool("update_event", "Change an event", canAllow: true, .asks),
                tool("create_event", "Add an event", canAllow: true, .asks)], usedByRoutines: ["Morning review", "Week ahead"]),
            ProdServer(id: "tasks", name: "Tasks", isReachable: false, unreachableSince: at(0, 6, 10), tools: [
                tool("list_tasks", "List tasks", canAllow: true, .runs), tool("create_task", "Add a task", canAllow: true, .asks)]),
            ProdServer(id: "notes", name: "Notes", tools: [
                tool("search_notes", "Search notes", canAllow: true, .asks, new: true), tool("create_note", "Add a note", canAllow: true, .asks, new: true)])
        ]
        routineList = [
            ProdRoutine(id: "r1", name: "Morning review", scheduleText: "Weekdays at 07:00", days: [1, 2, 3, 4, 5], times: ["07:00"],
                        isEnabled: true, nextRun: at(1, 7), lastRuns: [.done, .done, .done, .missed, .done, .done, .needsApproval],
                        serverIds: ["mail", "calendar", "tasks"], version: 3, rehearsedVersion: 3,
                        runs: [ProdRun(id: "a1", mark: .done, started: at(-1, 7), ended: at(-1, 7, 2)),
                               ProdRun(id: "a2", mark: .needsApproval, started: at(0, 7), ended: at(0, 7, 2))]),
            ProdRoutine(id: "r2", name: "Follow-up chaser", scheduleText: "Daily at 06:30 and 12:00", days: [1, 2, 3, 4, 5, 6, 7], times: ["06:30", "12:00"],
                        isEnabled: true, nextRun: at(0, 12), lastRuns: [.done, .done, .failed], problem: "Didn't run at 06:30. The mail sign-in expired.",
                        signInHelp: "On your Mac, open Mail and sign in again.", serverIds: ["mail"], rehearsedVersion: 1,
                        runs: [ProdRun(id: "b1", mark: .done, started: at(-1, 6, 30), ended: at(-1, 6, 31)),
                               ProdRun(id: "b2", mark: .failed, started: at(0, 6, 30), ended: at(0, 6, 30),
                                       problem: "The mail sign-in expired.")]),
            ProdRoutine(id: "r3", name: "Week ahead", scheduleText: "Sundays at 18:00", days: [7], times: ["18:00"],
                        isEnabled: false, pausedReason: "Paused since 3 January", lastRuns: [.done, .done], serverIds: ["calendar"])
        ]
    }

    private func event(_ id: String, _ title: String, day: Int, _ hour: Int, _ minute: Int, length: Int,
                       detail: String = "", people: [String] = [], flags: [ProdFlag] = []) -> ProdEvent {
        let start = calendar.date(byAdding: .minute, value: day * 1440 + hour * 60 + minute, to: calendar.startOfDay(for: now))!
        return ProdEvent(id: id, title: title, start: start, end: start.addingTimeInterval(Double(length) * 60),
                         detail: detail, people: people, flags: flags)
    }

    func today() async throws -> ProdToday {
        ProdToday(date: now, checkedAt: now, proposals: proposals.filter { $0.state == .pending }, events: [
            event("e1", "Stand-up", day: 0, 9, 30, length: 15, detail: "15 min, video"),
            event("e2", "Dentist", day: 0, 14, 0, length: 60, detail: "Leave by 13:35"),
            event("e3", "Design sync", day: 0, 14, 30, length: 45, detail: "45 min", people: ["Lena", "Marco"], flags: [.clash])
        ], tasks: taskList.filter { $0.section == .today && $0.doneAt == nil })
    }

    func upcoming() async throws -> [ProdDay] {
        let start = calendar.startOfDay(for: now)
        return (1...14).map { offset in
            let date = calendar.date(byAdding: .day, value: offset, to: start)!
            var events: [ProdEvent] = []
            var due: [ProdTask] = []
            var routines: [String] = []
            if offset == 1 {
                events = [event("u1", "Early train to Leeds", day: 1, 7, 45, length: 120, detail: "Platform to be confirmed", flags: [.early])]
                var tentative = event("u2", "Call with Priya", day: 1, 14, 0, length: 30, detail: "Once you approve the reply")
                tentative.isTentative = true
                tentative.proposalId = "p1"
                events.append(tentative)
                routines = ["Morning review"]
            }
            if offset == 3 { due = taskList.filter { $0.id == "t4" } }
            if offset == 4 { events = [event("u3", "Planning", day: 4, 10, 0, length: 60, detail: "Room 2", people: ["Lena"])] }
            return ProdDay(date: date, events: events, due: due, routines: routines)
        }
    }

    func tasks() async throws -> [ProdTask] { taskList }
    func pendingProposals() async throws -> [ProdProposal] { proposals.filter { $0.state == .pending } }

    func proposal(id: String) async throws -> ProdProposal {
        guard let found = proposals.first(where: { $0.id == id }) else { throw ProductivityError.notFound }
        return found
    }

    private func pendingIndex(_ id: String, _ argsHash: String?) throws -> Int {
        guard let i = proposals.firstIndex(where: { $0.id == id }) else { throw ProductivityError.notFound }
        guard proposals[i].state == .pending else { throw ProductivityError.changed }
        if let argsHash, proposals[i].argsHash != argsHash { throw ProductivityError.changed }
        return i
    }

    func approve(id: String, argsHash: String) async throws -> ProdProposal.State {
        let i = try pendingIndex(id, argsHash)
        proposals[i].state = .executed
        return .executed
    }

    func discard(id: String) async throws {
        proposals[try pendingIndex(id, nil)].state = .discarded
    }

    func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal {
        let i = try pendingIndex(id, argsHash)
        proposals[i].arguments = arguments
        proposals[i].revision += 1
        proposals[i].argsHash = "\(id)-r\(proposals[i].revision)"
        return proposals[i]
    }

    func addTask(title: String, clientId: UUID) async throws -> ProdTask {
        if let existing = taskList.first(where: { $0.id == clientId.uuidString }) { return existing }
        let task = ProdTask(id: clientId.uuidString, title: title)
        taskList.insert(task, at: 0)
        return task
    }

    func completeTask(id: String) async throws {
        guard let i = taskList.firstIndex(where: { $0.id == id }) else { throw ProductivityError.notFound }
        taskList[i].doneAt = now
    }

    func toolsServers() async throws -> [ToolsServer] {
        serverList.map { server in
            let program = server.id == "notes"
            return ToolsServer(server: server, entry: GatewayMCPServer(
                id: server.id, name: server.name, transport: program ? "stdio" : "http",
                url: program ? nil : "https://\(server.id).example.com/mcp",
                defaultEnabled: onForNewSessions.contains(server.id), sandbox: "srt"))
        }
    }

    func setDefault(serverId: String, enabled: Bool) async throws -> Bool {
        guard serverList.contains(where: { $0.id == serverId }) else { throw ProductivityError.notFound }
        if enabled { onForNewSessions.insert(serverId) } else { onForNewSessions.remove(serverId) }
        return enabled
    }

    func saveRules(serverId: String, tools: [ProdTool]) async throws {
        guard let i = serverList.firstIndex(where: { $0.id == serverId }) else { throw ProductivityError.notFound }
        serverList[i].tools = tools.map { tool in
            var saved = tool
            saved.isNew = false
            return saved
        }
    }

    private(set) var startedSessions: [[String]] = []
    private(set) var sentPrompts: [String] = []
    /// Tests make the next send fail with this.
    var sendPromptError: Error?

    func startSession(serverIds: [String], shell: Bool) async throws -> String {
        startedSessions.append(serverIds)
        return "sample-session"
    }

    func sendPrompt(sessionId: String, text: String) async throws {
        if let sendPromptError { throw sendPromptError }
        sentPrompts.append(text)
    }
    func routines() async throws -> [ProdRoutine] { routineList }

    private func routineIndex(_ id: String) throws -> Int {
        guard let i = routineList.firstIndex(where: { $0.id == id }) else { throw ProductivityError.notFound }
        return i
    }

    func routine(id: String) async throws -> ProdRoutine { routineList[try routineIndex(id)] }

    func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine {
        routineList[try routineIndex(routine.id)] = routine
        return routine
    }

    func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine {
        let i = try routineIndex(id)
        if enabled, routineList[i].rehearsedVersion != routineList[i].version { throw ProductivityError.notRehearsed }
        routineList[i].isEnabled = enabled
        routineList[i].pausedReason = enabled ? nil : "Paused by you"
        return routineList[i]
    }

    func deleteRoutine(id: String) async throws { routineList.remove(at: try routineIndex(id)) }

    func templates() async throws -> [ProdTemplate] {
        [ProdTemplate(id: "morning", name: "Morning review", detail: "Mail, calendar and tasks before you start"),
         ProdTemplate(id: "chaser", name: "Follow-up chaser", detail: "Replies you're still waiting for"),
         ProdTemplate(id: "week", name: "Week ahead", detail: "Clashes and preparation for the next week")]
    }

    // Model-drafted routines. Tests script the gateway's answers with these; by default a draft is saved at once.
    var draftStartReply: ProdDraft?
    var draftStartError: Error?
    var draftStatusReplies: [ProdDraft] = []
    private(set) var draftStatusCount = 0
    private(set) var draftStartCalls: [(description: String, serverIds: [String])] = []
    private(set) var draftCancelCalls: [String] = []
    /// Tests hold an answer back with these, to make it arrive late.
    var draftStartHook: (() async throws -> Void)?
    var draftStatusHook: (() async -> Void)?
    var draftScope = ""

    func draftStart(description: String, serverIds: [String]) async throws -> ProdDraft {
        draftStartCalls.append((description, serverIds))
        if let draftStartHook { try await draftStartHook() }
        if let draftStartError { throw draftStartError }
        if let draftStartReply { return draftStartReply }
        let routine = try await draftRoutine(description: description)
        if let i = routineList.firstIndex(where: { $0.id == routine.id }) { routineList[i].serverIds = serverIds }
        return ProdDraft(id: "draft-\(routine.id)", state: .done, routineId: routine.id, reason: nil)
    }

    func draftStatus(draftId: String?) async throws -> ProdDraft {
        draftStatusCount += 1
        // The last scripted answer repeats, as the gateway keeps its latest draft.
        var reply = ProdDraft(id: nil, state: .none, routineId: nil, reason: nil)
        if let first = draftStatusReplies.first {
            reply = first
            if draftStatusReplies.count > 1 { draftStatusReplies.removeFirst() }
        }
        if let draftStatusHook { await draftStatusHook() }
        return reply
    }

    func draftCancel(draftId: String) async throws -> ProdDraft {
        draftCancelCalls.append(draftId)
        return ProdDraft(id: draftId, state: .cancelled, routineId: nil, reason: nil)
    }

    func draftRoutine(description: String) async throws -> ProdRoutine {
        let routine = ProdRoutine(id: "r\(routineList.count + 1)", name: String(description.prefix(40)), scheduleText: "Weekdays at 07:00",
                                  days: [1, 2, 3, 4, 5], times: ["07:00"], isEnabled: false, lastRuns: [], serverIds: ["mail", "calendar", "tasks"])
        routineList.append(routine)
        return routine
    }

    func rehearse(routineId: String) async throws -> ProdRehearsal {
        let i = try routineIndex(routineId)
        routineList[i].rehearsedVersion = routineList[i].version
        return ProdRehearsal(summary: "Nothing was changed. It read 31 mails, 6 events and 14 tasks in 1 min 48 s.",
                             wouldAsk: proposals, stopped: [])
    }

    func files(routineId: String) async throws -> ProdRoutineFiles {
        _ = try routineIndex(routineId)
        if let stored = fileStore[routineId] { return stored }
        let files = ProdRoutineFiles(versions: [
            .init(number: 3, isCurrent: true, note: "Rehearsed today at 06:20",
                  agent: "---\nname: morning-review\ndescription: Read mail, calendar and tasks\n---\nSummarise what needs a decision today.\nDraft replies. Never send.",
                  skill: "---\nname: morning-review\n---\n1. Read unread mail.\n2. Read today's events.\n3. List due tasks."),
            .init(number: 2, isCurrent: false, note: "Edited 8 January",
                  agent: "---\nname: morning-review\ndescription: Read mail and calendar\n---\nSummarise what needs a decision today.",
                  skill: "---\nname: morning-review\n---\n1. Read unread mail.\n2. Read today's events.")
        ])
        fileStore[routineId] = files
        return files
    }

    func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles {
        var files = try await self.files(routineId: routineId)
        guard files.versions.first(where: \.isCurrent)?.number == currentVersion else { throw ProductivityError.staleVersion }
        for i in files.versions.indices { files.versions[i].isCurrent = false }
        files.versions.insert(.init(number: currentVersion + 1, isCurrent: true, note: "Edited just now", agent: agent, skill: skill), at: 0)
        fileStore[routineId] = files
        let r = try routineIndex(routineId)
        routineList[r].version = currentVersion + 1
        routineList[r].isEnabled = false
        routineList[r].pausedReason = "Paused until rehearsed"
        return files
    }
}
#endif
