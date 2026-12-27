import Foundation

// Builder: describe (docs/design/productivity-area-plan.md, 6.9; docs/design/routine-model-draft.md, section 10).
// A model drafts the routine from the words and the servers the person picks. The gateway validates the draft and
// never takes rules from the model; this model only sends text and reads the draft's state.

/// Rules for the description field.
enum RoutineDescriptionRules {
    static let maxCharacters = 4_000
    /// The gateway's own cap on the description (routine-model-draft.md, section 6).
    static let maxBytes = 16 * 1024

    static func trimmed(_ text: String) -> String {
        // The gateway refuses control characters other than newline and tab, so pasted CR line ends are changed.
        text.replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
            .trimmingCharacters(in: .whitespacesAndNewlines)
    }

    static func isWithinLimit(_ text: String) -> Bool {
        text.count <= maxCharacters && text.utf8.count <= maxBytes
    }

    static func canDraft(_ text: String) -> Bool {
        !trimmed(text).isEmpty && isWithinLimit(text)
    }
}

/// Error text shared by the routine screens. A `ProductivityError` has its own fixed text.
enum RoutineErrorText {
    static func text(_ error: Error) -> String {
        if let known = error as? ProductivityError { return known.message }
        return "Something went wrong. Try again."
    }
}

@MainActor
final class RoutineBuilderModel: ObservableObject {
    enum Phase: Equatable {
        case idle
        case drafting
        /// The text stays in the field so the person can try again.
        case failed(String)
        case offline
    }

    /// Where the description is kept until a draft is done, so a relaunch or a return to the screen does not lose it.
    static let pendingDescriptionKey = "productivity.routineBuilder.pendingDescription"
    /// The draft made from the kept words: its id, "" when the gateway started none, absent while unanswered.
    private static let pendingDraftKey = "productivity.routineBuilder.pendingDraft"
    /// The last ended draft this device has shown, so it is not opened again.
    private static let seenDraftKey = "productivity.routineBuilder.seenDraft"
    static let draftLostText = "The draft did not finish. Check Routines before you try again. Your text is still here."

    @Published var text: String = ""
    @Published private(set) var templates: [ProdTemplate] = []
    @Published private(set) var templatesFailed: String?
    @Published private(set) var phase: Phase = .idle
    /// Set when a draft exists. The view pushes the review for it and clears this.
    @Published var draftedRoutineId: String?
    /// The servers the owner has on the gateway. Empty until loaded.
    @Published private(set) var servers: [ProdServer] = []
    @Published private(set) var serversFailed: String?
    /// The servers the routine may use. None is selected by default; a source session's servers are preselected when known.
    @Published var selectedServerIds: Set<String>
    /// When the running draft was first seen by this screen. The view shows the elapsed time from it.
    @Published private(set) var draftStartedAt: Date?
    /// Why a cancel or a status read did not go through.
    @Published private(set) var cancelNotice: String?

    /// How often a running draft is read again. Tests shorten it.
    var pollNanoseconds: UInt64 = 3_000_000_000

    private let service: any ProductivityService
    private let sourceServerIds: [String]
    private let defaults: UserDefaults
    private let now: () -> Date
    private var draftTask: Task<Void, Never>?
    private var lastTemplateText: String?
    /// The template whose text fills the field, while the field still holds only that text. A draft then uses the
    /// gateway's template by id; any edit to the text makes it a draft from words.
    private var templateOnly: ProdTemplate?
    /// The gateway's id of the draft this screen is waiting for. Nil when none is running or it is not known yet.
    private var runningDraftId: String?
    /// True from the tap until the gateway answers `draftStart`. A cancel in that time is sent after the answer.
    private var startUnanswered = false
    private var cancelRequested = false
    /// Changes with every move of the draft, so an answer asked for before the move is dropped.
    private var epoch = 0

    private enum Source: Equatable {
        case description(String)
        case template(String)
    }

    init(
        service: any ProductivityService,
        sourceServerIds: [String] = [],
        defaults: UserDefaults = .standard,
        now: @escaping () -> Date = { Date() }
    ) {
        self.service = service
        self.sourceServerIds = sourceServerIds
        self.selectedServerIds = Set(sourceServerIds)
        self.defaults = defaults
        self.now = now
    }

    var canDraft: Bool {
        RoutineDescriptionRules.canDraft(text) && phase != .drafting
    }

    var isOverLimit: Bool {
        !RoutineDescriptionRules.isWithinLimit(text)
    }

    var characterCount: Int {
        text.count
    }

    /// The plain draft (no servers, saved off) is offered after a gateway draft failed, with the text still there.
    var canUsePlainDraft: Bool {
        if case .failed = phase { return RoutineDescriptionRules.canDraft(text) }
        return false
    }

    /// The servers chosen, in the gateway's list order. Before the list loads, the selection as it is.
    var chosenServerIds: [String] {
        if servers.isEmpty { return selectedServerIds.sorted() }
        return servers.map(\.id).filter(selectedServerIds.contains)
    }

    func loadTemplates() async {
        do {
            templates = try await service.templates()
            templatesFailed = nil
        } catch {
            templatesFailed = RoutineErrorText.text(error)
        }
    }

    func loadServers() async {
        do {
            let listed = try await service.toolsServers().map(\.server)
            servers = listed
            serversFailed = nil
            selectedServerIds = selectedServerIds.intersection(listed.map(\.id))
        } catch {
            serversFailed = RoutineErrorText.text(error)
        }
    }

    func toggleServer(_ id: String) {
        if selectedServerIds.contains(id) {
            selectedServerIds.remove(id)
        } else {
            selectedServerIds.insert(id)
        }
    }

    /// The service takes text only, not a template id, so a template fills the field.
    /// Text the person typed is kept: the template is added under it.
    func choose(_ template: ProdTemplate) {
        guard phase != .drafting else { return }
        let fill = "\(template.name): \(template.detail)"
        if RoutineDescriptionRules.trimmed(text).isEmpty || text == lastTemplateText {
            text = fill
            lastTemplateText = fill
            templateOnly = template
        } else {
            text += "\n" + fill
            templateOnly = nil
        }
    }

    func startDraft() {
        guard canDraft else { return }
        let source = source()
        // Set before the task runs, so a second tap finds the draft already under way.
        begin()
        if case .description = source { startUnanswered = true }
        draftTask = Task { await perform(source) }
    }

    private func begin() {
        epoch += 1
        phase = .drafting
        draftStartedAt = now()
        cancelNotice = nil
        cancelRequested = false
        startUnanswered = false
        runningDraftId = nil
    }

    /// The template by id when the field holds only that template's text, else the words the person typed.
    private func source() -> Source {
        if let templateOnly, text == "\(templateOnly.name): \(templateOnly.detail)" {
            return .template(templateOnly.id)
        }
        return .description(RoutineDescriptionRules.trimmed(text))
    }

    /// Stops the draft. On the gateway the draft is cancelled; a draft already saved stays and opens its routine.
    /// The text is kept.
    func cancelDraft() async {
        guard phase == .drafting else { return }
        if startUnanswered {
            // The gateway has no id to cancel yet. The task is left running: it cancels when the answer comes.
            cancelRequested = true
            cancelNotice = "Cancelling."
            return
        }
        guard let id = runningDraftId else {
            // A template or plain draft, which the gateway saves at once and cannot cancel.
            draftTask?.cancel()
            draftTask = nil
            toIdle()
            return
        }
        await cancelOnGateway(id)
    }

    private func cancelOnGateway(_ id: String) async {
        epoch += 1
        do {
            let draft = try await service.draftCancel(draftId: id)
            cancelNotice = nil
            apply(draft)
        } catch {
            cancelNotice = "Couldn't cancel the draft. It may still finish. Check again in a moment."
        }
    }

    private func toIdle() {
        epoch += 1
        cancelRequested = false
        cancelNotice = nil
        runningDraftId = nil
        draftStartedAt = nil
        phase = .idle
    }

    /// The plain draft, with the words only: the gateway's `routines/draft`, which takes no servers.
    func draftPlain() async {
        guard canDraft || canUsePlainDraft else { return }
        begin()
        let words = RoutineDescriptionRules.trimmed(text)
        await runPlain(clearsKeptWords: true) { try await self.service.draftRoutine(description: words) }
    }

    /// The old entry point, used by tests: starts a draft and returns when it has ended or is handed to the poll.
    func draft() async {
        startDraft()
        await draftTask?.value
    }

    private func perform(_ source: Source) async {
        if Task.isCancelled { return }
        switch source {
        case .template(let id):
            await runPlain(clearsKeptWords: false) { try await self.service.draftRoutine(template: id) }
        case .description(let words):
            await gatewayDraft(words)
        }
    }

    /// Starts a draft on the gateway. A gateway without the method gets the plain path.
    private func gatewayDraft(_ words: String) async {
        if cancelRequested {
            toIdle()
            return
        }
        store(words, Self.pendingDescriptionKey)
        store(nil, Self.pendingDraftKey)
        do {
            let started = try await service.draftStart(description: words, serverIds: chosenServerIds)
            startUnanswered = false
            store(started.id, Self.pendingDraftKey)
            if cancelRequested, started.state == .running, let id = started.id {
                runningDraftId = id
                await cancelOnGateway(id)
            } else {
                apply(started)
            }
        } catch ProductivityError.unavailable {
            startUnanswered = false
            store("", Self.pendingDraftKey)
            if cancelRequested {
                toIdle()
                return
            }
            await runPlain(clearsKeptWords: true) { try await self.service.draftRoutine(description: words) }
        } catch {
            startUnanswered = false
            // Offline, the request may have reached the gateway. A refusal started nothing.
            if (error as? ProductivityError) != .offline { store("", Self.pendingDraftKey) }
            if cancelRequested, (error as? ProductivityError) != .offline {
                toIdle()
                return
            }
            epoch += 1
            phase = Self.failure(for: error)
            draftStartedAt = nil
        }
    }

    /// Runs a draft that the gateway saves at once (a template, or the plain path) and records the result.
    private func runPlain(clearsKeptWords: Bool, _ work: () async throws -> ProdRoutine) async {
        do {
            let routine = try await work()
            if Task.isCancelled { return }
            finishSaved(routineId: routine.id, clearsKeptWords: clearsKeptWords)
        } catch {
            if Task.isCancelled { return }
            epoch += 1
            phase = Self.failure(for: error)
            draftStartedAt = nil
        }
    }

    /// Reads a draft's state and moves the screen to it.
    private func apply(_ draft: ProdDraft) {
        epoch += 1
        switch draft.state {
        case .running:
            runningDraftId = draft.id
            phase = .drafting
            if draftStartedAt == nil { draftStartedAt = now() }
            // A start whose answer was lost: this is the draft of the kept words.
            if stored(Self.pendingDescriptionKey) != nil, stored(Self.pendingDraftKey) == nil {
                store(draft.id, Self.pendingDraftKey)
            }
        case .done:
            guard let routineId = draft.routineId else {
                end(draft, as: .failed(Self.draftFailureText(nil)))
                return
            }
            // Another device's draft must not remove the words kept here.
            let pending = stored(Self.pendingDraftKey)
            store(draft.id, Self.seenDraftKey)
            finishSaved(routineId: routineId, clearsKeptWords: pending == nil || pending == draft.id)
        case .failed:
            end(draft, as: .failed(Self.draftFailureText(draft.reason)))
        case .cancelled:
            end(draft, as: .idle)
        case .none:
            if runningDraftId != nil { lose() }
        }
    }

    private func end(_ draft: ProdDraft, as phase: Phase) {
        store(draft.id, Self.seenDraftKey)
        runningDraftId = nil
        draftStartedAt = nil
        self.phase = phase
    }

    /// The gateway no longer has the draft (it restarted, or a newer draft replaced it).
    private func lose() {
        epoch += 1
        store("", Self.pendingDraftKey)
        runningDraftId = nil
        draftStartedAt = nil
        cancelNotice = nil
        phase = .failed(Self.draftLostText)
    }

    private func finishSaved(routineId: String, clearsKeptWords: Bool) {
        epoch += 1
        if clearsKeptWords {
            store(nil, Self.pendingDescriptionKey)
            store(nil, Self.pendingDraftKey)
        }
        runningDraftId = nil
        draftStartedAt = nil
        cancelNotice = nil
        draftedRoutineId = routineId
        phase = .idle
    }

    /// An ended draft is shown when this screen waits for it, or when it was made from the words kept here (the
    /// person left before it ended). Otherwise an old draft would open its routine again.
    private func shouldShowEnded(_ draft: ProdDraft) -> Bool {
        if runningDraftId != nil { return true }
        guard stored(Self.pendingDescriptionKey) != nil else { return false }
        if let pending = stored(Self.pendingDraftKey) { return pending == draft.id }
        return draft.id != stored(Self.seenDraftKey)
    }

    /// Reads the draft this screen waits for, or the latest one when it has none.
    func refreshDraft() async {
        // A start or a plain draft is in flight: the latest draft on the gateway is an older one.
        if phase == .drafting && runningDraftId == nil { return }
        let asked = epoch
        let draft: ProdDraft
        do {
            draft = try await service.draftStatus(draftId: runningDraftId)
        } catch {
            if asked == epoch, phase == .drafting {
                cancelNotice = "Couldn't check the draft. It may still be running."
            }
            return
        }
        if Task.isCancelled || asked != epoch { return }
        if phase == .drafting { cancelNotice = nil }
        switch draft.state {
        case .running:
            apply(draft)
        case .done, .failed, .cancelled:
            if shouldShowEnded(draft) { apply(draft) }
        case .none:
            if runningDraftId != nil || !(stored(Self.pendingDraftKey) ?? "").isEmpty { lose() }
        }
    }

    /// Runs for as long as the screen is shown: restores kept words, reads the draft on appear, then polls a running
    /// draft every few seconds. The caller cancels the task when the screen goes away; the draft goes on at the gateway.
    func watchDraft() async {
        restoreKeptWords()
        await refreshDraft()
        while !Task.isCancelled {
            do {
                try await Task.sleep(nanoseconds: pollNanoseconds)
            } catch {
                return
            }
            if phase == .drafting, runningDraftId != nil {
                await refreshDraft()
            }
        }
    }

    /// Fills the field with kept words when it is empty, so a relaunch keeps the description.
    private func restoreKeptWords() {
        guard RoutineDescriptionRules.trimmed(text).isEmpty,
              let kept = stored(Self.pendingDescriptionKey) else { return }
        text = kept
    }

    private func scoped(_ key: String) -> String {
        service.draftScope.isEmpty ? key : "\(key).\(service.draftScope)"
    }

    private func stored(_ key: String) -> String? {
        defaults.string(forKey: scoped(key))
    }

    private func store(_ value: String?, _ key: String) {
        if let value {
            defaults.set(value, forKey: scoped(key))
        } else {
            defaults.removeObject(forKey: scoped(key))
        }
    }

    static func failure(for error: Error) -> Phase {
        if let known = error as? ProductivityError {
            return known == .offline ? .offline : .failed(known.message)
        }
        return .failed("The routine wasn't drafted. Your text is still here.")
    }

    /// The fixed text for a failed draft, from the gateway's reason. An unknown reason gets the generic text.
    static func draftFailureText(_ reason: String?) -> String {
        switch reason {
        case "time_limit": return "The draft ran out of time. Your text is still here."
        case "no_draft": return "The model did not write a routine. Your text is still here."
        case "invalid_draft": return "The routine the model wrote was not valid. Your text is still here."
        case "agent_error": return "The model stopped with an error. Your text is still here."
        case "session_refused": return "The gateway could not start the model. Your text is still here."
        default: return "The routine wasn't drafted. Your text is still here."
        }
    }

    /// Elapsed time as m:ss, or h:mm:ss from an hour. Never negative.
    static func elapsedText(from start: Date, to now: Date) -> String {
        let total = max(0, Int(now.timeIntervalSince(start)))
        let hours = total / 3600
        let minutes = (total % 3600) / 60
        let seconds = total % 60
        if hours > 0 { return String(format: "%d:%02d:%02d", hours, minutes, seconds) }
        return String(format: "%d:%02d", minutes, seconds)
    }
}
