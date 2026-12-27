import Foundation
import ACPClient

// Screen models for the productivity area (docs/design/productivity-area-plan.md, sections 5 and 6).
// These are app-side shapes. The wire types in ACPClient (tasks 11.2, 13.5, 14.3) are not built yet.
// Text from mail, calendar or a model is shown as plain text.

struct ProdProposal: Identifiable, Equatable {
    enum State: String { case pending, executing, executed, failed, unknown, discarded, expired }
    enum Verb: String { case sendReply = "Send reply", moveEvent = "Move the event", addTasks = "Add 2 tasks", runTool = "Run tool" }
    struct Argument: Identifiable, Equatable {
        var key: String
        var value: String
        var id: String { key }
    }
    struct Source: Equatable {
        var from: String
        var time: String
        var quote: String
    }

    var id: String
    var kind: String            // "email", "calendar", "task"
    var title: String
    var summary: String
    var toolName: String
    var verb: Verb
    var arguments: [Argument]   // every non-empty argument, in order
    var argsHash: String
    var revision: Int = 1
    var whatRuns: String
    var expires: Date
    var source: Source?
    var state: State = .pending
    /// The approve button's words when the verb is not enough, such as "Run send_message" for a gateway tool.
    var approveLabel: String? = nil
    /// Set when this phone cannot show the whole action. Approve stays off and the text says why.
    var blockReason: String? = nil
}

/// A note the assistant wrote about an event or task. Plain text only: it is model output that mail can influence,
/// so its hidden characters are already marked when it reaches the screen (`GatewayAgendaMapping`).
struct ProdAssistantNote: Equatable {
    var text: String
    /// When the run wrote it. Nil when the gateway did not send a valid time.
    var created: Date?
}

struct ProdEvent: Identifiable, Equatable {
    var id: String
    var title: String
    var start: Date
    var end: Date
    var detail: String
    var people: [String] = []
    var isAllDay = false
    var flags: [ProdFlag] = []
    var isTentative = false
    var proposalId: String?
    var assistantNote: ProdAssistantNote? = nil
    /// The assistant's note that preparation is missing for this event. Shown apart from `assistantNote`.
    var missingPreparation: ProdAssistantNote? = nil
}

/// One task in "Worth planning now" (design 6.17). `reason` says why it is listed; `note` is the assistant's text.
struct ProdPlanItem: Identifiable, Equatable {
    enum Reason: Equatable { case missingPreparation, noTimeSetAside }
    var serverId: String
    var itemId: String
    var title: String
    var due: Date?
    var reason: Reason
    var note: ProdAssistantNote?
    var id: String { "\(serverId)/\(itemId)" }
}

enum ProdFlag: String, Equatable {
    case clash = "Clash"
    case early = "Early start"
    case noTimeSetAside = "No time set aside"
    case missingPreparation = "Missing preparation"
}

struct ProdTask: Identifiable, Equatable {
    enum Section: String, CaseIterable { case today = "Today", week = "This week", later = "Later" }
    var id: String
    var title: String
    var note: String = ""
    var due: Date?
    var origin: String?
    var doneAt: Date?
    var section: Section = .today
    var flags: [ProdFlag] = []
    /// False when the gateway's rules do not allow completing the task from the phone.
    var canComplete = true
    /// Done, but the gateway did not say when. `doneAt` then only marks it as done and is not shown.
    var doneTimeUnknown = false
    var assistantNote: ProdAssistantNote? = nil
    /// The assistant's note that preparation is missing for this task. Shown apart from `assistantNote`.
    var missingPreparation: ProdAssistantNote? = nil
    /// Where the task comes from, shown only when the gateway's own list and a server both have tasks in the answer
    /// (simplify-build-plan 6). Nil otherwise.
    var sourceName: String? = nil
}

struct ProdDay: Identifiable, Equatable {
    var date: Date
    var events: [ProdEvent]
    var due: [ProdTask]
    var routines: [String]
    var id: Date { date }
    var count: Int { events.count + due.count }
}

struct ProdSourceError: Identifiable, Equatable {
    var source: String
    var message: String
    /// The first read has not finished, which is not a failure.
    var isPending = false
    var id: String { source }
}

struct ProdToday: Equatable {
    var date: Date
    var checkedAt: Date
    var proposals: [ProdProposal]
    var events: [ProdEvent]
    var tasks: [ProdTask]
    var errors: [ProdSourceError] = []
    /// False when the gateway has no calendar or task server mapped yet (the screens say so).
    var configured = true
    /// False when the gateway's rules do not allow adding tasks from the phone.
    var canAddTask = true
    /// True when the gateway reads a calendar from a server.
    var calendarInUse = true
}

/// A routine's narrowing word, and a tool's choice. `runs` is Allow on the Tools screen, `asks` is Ask, `off` is Off
/// (simplify 4.2). Routines keep the word they had.
enum ProdRule: CaseIterable { case runs, asks, off }

/// Why the owner allows a tool to run without asking (simplify 4.2): it only reads, or what it does can be undone.
enum ProdAllowReason: String, CaseIterable, Equatable { case reads, undoable }

struct ProdTool: Identifiable, Equatable {
    var name: String
    var title: String
    /// What a call gets now: `runs` is Allow, `asks` is Ask, `off` is Off.
    var rule: ProdRule
    /// The gateway has no review of this tool's present definition. It starts at Ask until the owner saves it.
    var isNew = false
    /// False for a tool that sends or deletes: it can only ask, never run.
    var canAllow = false
    /// The server's own description and input schema, shown so the owner can read what they review. Untrusted text.
    var definition: String = ""
    var schema: String = ""
    /// The hash and rules revision of the definition on screen. A save sends these and no others.
    var schemaHash: String = ""
    var revision: Int = 0
    /// The reason the owner gave for Allow, chosen on the Tools screen. Nil for Ask and Off.
    var allowReason: ProdAllowReason?
    var id: String { name }
}

/// One MCP server with its tools, as the Tools screen and the routines read it.
struct ProdServer: Identifiable, Equatable {
    var id: String
    var name: String
    var isReachable = true
    var unreachableSince: Date?
    var tools: [ProdTool]
    var usedByRoutines: [String] = []
    var signInHelp: String?
    /// Tools with no review yet. Their count is the gateway's `new` count.
    var toReview: Int { tools.filter(\.isNew).count }
    func count(_ rule: ProdRule) -> Int { tools.filter { $0.rule == rule }.count }
}

enum ProdRunMark: String { case done = "Done", needsApproval = "Needs approval", failed = "Failed", missed = "Missed", running = "Running" }

struct ProdRoutine: Identifiable, Equatable {
    var id: String
    var name: String
    var scheduleText: String
    var days: Set<Int>          // 1 = Monday ... 7 = Sunday
    var times: [String]         // "07:00"
    var isEnabled: Bool
    var pausedReason: String?
    var nextRun: Date?
    var lastRuns: [ProdRunMark]
    var problem: String?
    var signInHelp: String?
    var serverIds: [String]
    var version: Int = 1
    var rehearsedVersion: Int?
    var expiryHours = 12
    var runMinutes = 10
    var maxActions = 15
    var modelText: String = "Qwen 35B on your Mac"
    /// The runner the routine's agent uses (gateway `runner`). Nil when the gateway has none set.
    var runner: String? = nil
    /// Stricter tool rules saved on the routine, keyed "serverId/tool". The gateway sends and keeps them.
    var narrow: [String: ProdRule] = [:]
    /// The same runs as `lastRuns` with their times, oldest first. The wide week grid needs them.
    var runs: [ProdRun] = []
    /// The zone the routine's schedule runs in (the gateway's `timezone`). Its times, runs and next run show in it.
    var timeZone: TimeZone = .current
    /// The schedule as the gateway holds it, every kind (D-169). A save sends it back, so an edit of another
    /// field never changes or drops it. Nil for the sample data, which saves the weekly shape.
    var schedule: GatewayRoutineSchedule? = nil

    /// What a save sends. A weekly schedule is always the days and times above, so an edit of them cannot be
    /// lost behind the copy that was read; every other kind is sent as the gateway holds it.
    var scheduleToSave: GatewayRoutineSchedule {
        if let schedule, schedule.kind != .weekly { return schedule }
        return GatewayRoutineSchedule(days: days.sorted(), times: times)
    }
}

struct ProdRun: Identifiable, Equatable {
    var id: String
    var mark: ProdRunMark
    var started: Date
    var ended: Date?
    var problem: String?
    var sessionId: String?
}

/// The end of one run started now: the words the screen shows, and whether the run finished as done.
struct ProdRoutineRunOutcome: Equatable {
    var message: String
    var succeeded: Bool
}

struct ProdRehearsal: Equatable {
    var summary: String
    var wouldAsk: [ProdProposal]
    var stopped: [String]
}

struct ProdRoutineFiles: Equatable {
    struct Version: Identifiable, Equatable {
        var number: Int
        var isCurrent: Bool
        var note: String
        var agent: String
        var skill: String
        var id: Int { number }
    }
    var versions: [Version]
    /// The extra skills of the current version, read only (D-165). Empty for a routine with one skill.
    var skills: [Skill] = []

    struct Skill: Identifiable, Equatable {
        var name: String
        var content: String
        var id: String { name }
    }
}

struct ProdTemplate: Identifiable, Equatable {
    var id: String
    var name: String
    var detail: String
}
