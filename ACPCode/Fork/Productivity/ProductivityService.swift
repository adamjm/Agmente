import Foundation

/// What the productivity screens ask of the gateway. The screens depend only on this protocol.
/// No gateway implementation exists yet; `SampleProductivityService` stands in (tasks 11.x to 14.x).
@MainActor
protocol ProductivityService: ToolsService {
    func today() async throws -> ProdToday
    func upcoming() async throws -> [ProdDay]
    /// The next days and the "Worth planning now" list, from one read.
    func upcomingAndPlanning() async throws -> (days: [ProdDay], planning: [ProdPlanItem])
    /// Starts a workspace session that plans time for one task. Returns its id; the session is opened by the caller.
    func planTask(serverId: String, itemId: String) async throws -> String
    func tasks() async throws -> [ProdTask]
    func pendingProposals() async throws -> [ProdProposal]
    func proposal(id: String) async throws -> ProdProposal
    /// `argsHash` is the hash of what the person was shown.
    func approve(id: String, argsHash: String) async throws -> ProdProposal.State
    func discard(id: String) async throws
    func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal
    func addTask(title: String, clientId: UUID) async throws -> ProdTask
    func completeTask(id: String) async throws
    /// Reopens a task of the gateway's own list that was just finished (simplify-build-plan 6, "Undo").
    func undoCompleteTask(id: String) async throws
    /// Asks the gateway to read the calendar and task servers now (pull to refresh, 6.1).
    func refresh() async
    func startSession(serverIds: [String], shell: Bool) async throws -> String
    /// Sends the person's text to a session. Returns once the agent has it, not when the turn ends.
    func sendPrompt(sessionId: String, text: String) async throws
    func routines() async throws -> [ProdRoutine]
    func routine(id: String) async throws -> ProdRoutine
    func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine
    func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine
    func deleteRoutine(id: String) async throws
    func templates() async throws -> [ProdTemplate]
    func draftRoutine(description: String) async throws -> ProdRoutine
    func rehearse(routineId: String) async throws -> ProdRehearsal
    func files(routineId: String) async throws -> ProdRoutineFiles
    func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles
    /// A routine drafted from a template id (the gateway's own template, not text).
    func draftRoutine(template id: String) async throws -> ProdRoutine
    /// One run of the current version now. It must be rehearsed. Returns when the run has ended.
    func runNow(routineId: String) async throws -> ProdRoutineRunOutcome
    /// Starts a routine drafted by a model with the chosen servers. Answers at once with `running`; poll `draftStatus`.
    func draftStart(description: String, serverIds: [String]) async throws -> ProdDraft
    /// The draft with this id, or the latest draft when `draftId` is nil. `state` is `.none` when there is none.
    func draftStatus(draftId: String?) async throws -> ProdDraft
    /// Cancels a running draft. A draft already saved stays done, with its routine id.
    func draftCancel(draftId: String) async throws -> ProdDraft
    /// Which gateway a kept description belongs to, so it is never restored on another one.
    var draftScope: String { get }
}

/// A model-drafted routine as the gateway reports it. `id` is nil only for `state: .none`.
struct ProdDraft: Equatable {
    enum State: Equatable { case running, done, failed, cancelled, none }
    var id: String?
    var state: State
    var routineId: String?
    var reason: String?
}

/// Services that do not have the newer routine calls answer them as unavailable.
extension ProductivityService {
    var draftScope: String { "" }
    func refresh() async {}
    func sendPrompt(sessionId: String, text: String) async throws { throw ProductivityError.unavailable }
    func draftRoutine(template id: String) async throws -> ProdRoutine { throw ProductivityError.unavailable }
    func runNow(routineId: String) async throws -> ProdRoutineRunOutcome { throw ProductivityError.unavailable }
    func draftStart(description: String, serverIds: [String]) async throws -> ProdDraft { throw ProductivityError.unavailable }
    func draftStatus(draftId: String?) async throws -> ProdDraft { throw ProductivityError.unavailable }
    func draftCancel(draftId: String) async throws -> ProdDraft { throw ProductivityError.unavailable }
    func upcomingAndPlanning() async throws -> (days: [ProdDay], planning: [ProdPlanItem]) { (try await upcoming(), []) }
    func planTask(serverId: String, itemId: String) async throws -> String { throw ProductivityError.unavailable }
    func undoCompleteTask(id: String) async throws { throw ProductivityError.unavailable }
}

enum ProductivityError: Error, Equatable {
    case changed, expired, notFound, staleVersion, notRehearsed, offline, alreadyDecided
    /// The planning session was made, but its prompt was not sent. The session is the one to open.
    case planPromptNotSent(String)
    /// The gateway has no such feature yet (routines, today, tasks) or no productivity workspace.
    case unavailable
    /// The Mac answered but could not reach the service behind it. Nothing was sent, so it may be sent again.
    case serverUnreachable
    /// The gateway did not make the call (`not_sent`). Nothing was sent, so the same request may be sent again.
    case notSent
    /// The gateway is still running the same request (`in_progress`). Send it again with the same id later.
    case inProgress
    /// The outcome is not known: the answer could not be read. Send it again with the same id, never a new one.
    case unconfirmed
    /// The gateway refused the request for a reason it named. The text is plain words, never raw gateway output.
    case refused(String)

    var message: String {
        switch self {
        case .unavailable: return "This is not available on your gateway yet."
        case .refused(let text): return text
        case .serverUnreachable: return "Your Mac couldn't reach that service. Nothing was sent."
        case .notSent: return "Your Mac didn't send this. Nothing was sent."
        case .inProgress: return "Your Mac is still working on this."
        case .unconfirmed: return "Your Mac couldn't confirm this. Check your tasks before trying again."
        case .changed: return "This changed. Read it again."
        case .alreadyDecided: return "This was already decided. Nothing ran again."
        case .expired: return "Expired. Nothing was sent."
        case .notFound: return "This is no longer there."
        case .staleVersion: return "Changed elsewhere. Reload."
        case .notRehearsed: return "Rehearse this version before you turn it on."
        case .offline: return "Your Mac can't be reached."
        case .planPromptNotSent: return "The session opened, but its prompt was not sent. Nothing was planned."
        }
    }
}

/// A presence check before a rule or routine change. A control in the app only: the gateway cannot see it.
protocol ProductivityGate: Sendable {
    func confirm(reason: String) async -> Bool
}

/// For previews, the debug gallery and tests.
struct OpenProductivityGate: ProductivityGate {
    var result = true
    func confirm(reason: String) async -> Bool { result }
}
