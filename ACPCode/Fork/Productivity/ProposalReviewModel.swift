import Foundation

/// Logic for "Review an action" (plan 6.3). The view only renders this.
///
/// Rules this model keeps:
/// - Approve sends the `argsHash` of the proposal the person was last shown, and nothing else.
/// - A second tap while a request is in flight sends nothing, and a reload cannot turn the buttons back on.
/// - An expired proposal is not sent, edited or discarded, even if it expired while on screen.
/// - Characters that cannot be seen, or that reorder text, are shown as markers.
/// - After `changed`, the new text is loaded and shown. Nothing is sent until the person taps again.
/// - An expired, discarded, or answered proposal has no buttons.
@MainActor
final class ProposalReviewModel: ObservableObject {
    enum Phase: Equatable {
        case loading
        /// Pending and shown as read. Buttons are on.
        case ready
        /// The proposal changed since it was read. The new text is shown; nothing was sent.
        case changed
        /// A request is in flight. Buttons are off.
        case sending
        /// Approved; the time is already formatted for the screen.
        case sent(at: String)
        /// A generic failure from an action. The same proposal can still be acted on.
        case actionFailed(String)
        /// A failure while loading the proposal.
        case loadFailed(String)
        /// Closed; the state says why (executed, discarded, expired, failed, unknown, executing).
        case closed(ProdProposal.State)
        /// Someone else answered it. Nothing is sent from here.
        case answeredElsewhere
        /// The proposal is gone.
        case gone
        /// The Mac can't be reached. Read only.
        case offline
    }

    /// Mail-style fields first, in plan order, then every other non-empty argument.
    struct Fields: Equatable {
        var to: String?
        var subject: String?
        var body: String?
        var others: [ProdProposal.Argument]
    }

    /// The state pill: glyph plus word, never colour alone (D-103).
    struct Badge: Equatable {
        var text: String
        var glyph: String
        var tone: ForkTone
    }

    @Published private(set) var proposal: ProdProposal?
    @Published private(set) var phase: Phase = .loading
    @Published var isEditing = false
    @Published private(set) var editNote: String?
    /// What the request in flight is doing, so that Discard never reads as "Sending…".
    @Published private(set) var busyWord = "Sending…"

    /// Bumped by every load and action, so that a load that returns late is dropped.
    private var generation = 0
    /// The hash the editor's draft was made from.
    private var editBaseHash: String?

    let proposalId: String
    private let service: any ProductivityService
    private let now: () -> Date

    init(service: any ProductivityService, proposalId: String, now: @escaping () -> Date = { Date() }) {
        self.service = service
        self.proposalId = proposalId
        self.now = now
    }

    // MARK: Derived values

    static func fields(for arguments: [ProdProposal.Argument]) -> Fields {
        var fields = Fields(to: nil, subject: nil, body: nil, others: [])
        // Only plain blank space counts as empty. An argument made of invisible characters is still listed.
        for argument in arguments where !argument.value.allSatisfy({ " \n\r\t".contains($0) || $0 == "\r\n" }) {
            switch argument.key.lowercased() {
            case "to" where fields.to == nil: fields.to = argument.value
            case "subject" where fields.subject == nil: fields.subject = argument.value
            case "body" where fields.body == nil: fields.body = argument.value
            default: fields.others.append(argument)
            }
        }
        return fields
    }

    var fields: Fields { Self.fields(for: proposal?.arguments ?? []) }

    // MARK: Hidden and look-alike text

    /// The text with every invisible or reordering character replaced by a marker such as "⟨U+202E⟩".
    nonisolated static func visible(_ text: String) -> String {
        let scalars = Array(text.unicodeScalars)
        var out = String.UnicodeScalarView()
        for (index, scalar) in scalars.enumerated() {
            if isHidden(scalars, at: index) {
                out.append(contentsOf: String(format: "⟨U+%04X⟩", scalar.value).unicodeScalars)
            } else {
                out.append(scalar)
            }
        }
        return String(out)
    }

    nonisolated private static func isHidden(_ scalars: [Unicode.Scalar], at index: Int) -> Bool {
        let scalar = scalars[index]
        let next = index + 1 < scalars.count ? scalars[index + 1] : nil
        switch scalar.value {
        case 0x0A, 0x09, 0x20, 0xA0, 0x3000, 0xFE0E, 0xFE0F: return false
        case 0x0D: return next?.value != 0x0A
        case 0x2800: return true
        case 0x200D:
            // A joiner inside an emoji is part of the picture. Anywhere else it is hidden text.
            let previous = index > 0 ? scalars[index - 1] : nil
            func isEmoji(_ s: Unicode.Scalar?) -> Bool {
                guard let s else { return false }
                return s.value == 0xFE0F || (s.value > 0x2000 && s.properties.isEmoji)
            }
            return !(isEmoji(previous) && isEmoji(next))
        default: break
        }
        switch scalar.properties.generalCategory {
        case .control, .format, .lineSeparator, .paragraphSeparator, .spaceSeparator: return true
        default: return scalar.properties.isDefaultIgnorableCodePoint
        }
    }

    private static let recipientKeys: Set<String> = ["to", "cc", "bcc", "reply-to", "replyto", "recipient", "recipients", "invites"]

    /// Warnings about text that may not be what it looks like. Fixed wording.
    var warnings: [String] {
        guard let proposal else { return [] }
        var warnings: [String] = []
        let shown = [proposal.title, proposal.whatRuns, proposal.source?.from ?? "", proposal.source?.quote ?? ""]
            + proposal.arguments.flatMap { [$0.key, $0.value] }
        if shown.contains(where: { Self.visible($0) != $0 }) {
            warnings.append("Hidden characters are shown as ⟨U+…⟩. They are part of the text.")
        }
        for argument in proposal.arguments {
            let lookAlikeAddress = Self.recipientKeys.contains(argument.key.lowercased())
                && argument.value.unicodeScalars.contains { !$0.isASCII && $0.properties.isAlphabetic }
            if lookAlikeAddress || !argument.key.unicodeScalars.allSatisfy(\.isASCII) {
                warnings.append("\(Self.visible(argument.key)) has letters that can look like other letters. Check it.")
            }
        }
        return warnings
    }

    /// Buttons are on only for a pending proposal in a state the person can act from.
    var canAct: Bool {
        guard let proposal, proposal.state == .pending else { return false }
        switch phase {
        case .ready, .changed, .actionFailed: return true
        default: return false
        }
    }

    var approveTitle: String { proposal?.approveLabel ?? proposal?.verb.rawValue ?? "Approve" }

    /// Approve is on only when the whole action is shown here. Discard and edit do not need that.
    var canApprove: Bool { canAct && proposal?.blockReason == nil }

    /// Names the target, for VoiceOver: "Send reply to priya.nair@example.com".
    var approveAccessibilityLabel: String {
        guard let proposal else { return "Approve" }
        if let label = proposal.approveLabel { return Self.visible(label) }
        if proposal.verb == .sendReply, let to = fields.to {
            let more = fields.others.map(\.key).filter { ["cc", "bcc"].contains($0.lowercased()) }
            let extra = more.isEmpty ? "" : ", with \(more.joined(separator: " and ")) recipients"
            return "\(proposal.verb.rawValue) to \(Self.visible(to))\(extra)"
        }
        return proposal.verb.rawValue
    }

    var expiryText: String? {
        guard let proposal, proposal.state == .pending else { return nil }
        var when = ProdFormat.time(proposal.expires)
        if !ProdFormat.calendar.isDate(proposal.expires, inSameDayAs: now()) { when += " on \(ProdFormat.day(proposal.expires))" }
        return "Expires at \(when). If you do nothing, nothing is sent."
    }

    var badge: Badge? {
        switch phase {
        case .loading, .loadFailed, .gone: return nil
        case .ready, .changed, .actionFailed:
            return Badge(text: "Needs approval", glyph: "exclamationmark.circle", tone: .approval)
        case .sending:
            return Badge(text: busyWord, glyph: busyWord == "Sending…" ? "paperplane" : "hourglass", tone: .running)
        case .sent(let at):
            return Badge(text: "Sent at \(at)", glyph: "checkmark.circle", tone: .ok)
        case .answeredElsewhere:
            return Badge(text: "Answered elsewhere", glyph: "person.crop.circle.badge.checkmark", tone: .neutral)
        case .offline:
            return Badge(text: "Paused", glyph: "pause.circle", tone: .neutral)
        case .closed(let state):
            switch state {
            case .executed: return Badge(text: "Sent", glyph: "checkmark.circle", tone: .ok)
            case .executing: return Badge(text: "Sending…", glyph: "paperplane", tone: .running)
            case .failed: return Badge(text: "Failed", glyph: "xmark.octagon", tone: .error)
            case .unknown: return Badge(text: "Unknown", glyph: "questionmark.circle", tone: .neutral)
            case .discarded: return Badge(text: "Discarded", glyph: "trash", tone: .neutral)
            case .expired: return Badge(text: "Expired", glyph: "clock.badge.xmark", tone: .neutral)
            case .pending: return Badge(text: "Needs approval", glyph: "exclamationmark.circle", tone: .approval)
            }
        }
    }

    /// One line under the title, explaining the phase. Text is fixed, not from the model.
    var notice: String? {
        switch phase {
        case .changed: return "This changed. Read it again."
        case .actionFailed(let message), .loadFailed(let message): return message
        case .offline: return "Your Mac can't be reached. You can read this, but nothing can be sent from here."
        case .gone: return ProductivityError.notFound.message
        case .answeredElsewhere: return "Answered somewhere else. Nothing more to do here."
        case .closed(let state):
            switch state {
            case .expired: return ProductivityError.expired.message
            case .failed: return "This was not sent. Try again is not offered. Open the service and check."
            case .unknown: return "It is not known whether this was sent. Open the service and check. Nothing is sent again from here."
            case .discarded: return "Discarded. It stays in history for 7 days."
            default: return nil
            }
        case .ready: return proposal?.blockReason ?? editNote
        case .loading, .sending, .sent: return nil
        }
    }

    // MARK: Loading

    func load() async {
        // A request in flight owns the screen.
        guard phase != .sending else { return }
        generation += 1
        let mine = generation
        if proposal == nil { phase = .loading }
        do {
            let fetched = try await service.proposal(id: proposalId)
            guard mine == generation else { return }
            show(fetched)
        } catch {
            guard mine == generation else { return }
            switch error as? ProductivityError {
            case .offline?:
                phase = proposal == nil ? .loadFailed(ProductivityError.offline.message) : .offline
            case .notFound?:
                phase = .gone
            case let other?:
                phase = .loadFailed(other.message)
            case nil:
                phase = .loadFailed("This didn't load. Try again.")
            }
        }
    }

    private func show(_ fetched: ProdProposal) {
        // A send that may have arrived is never offered again from here.
        if phase == .closed(.unknown), fetched.state == .pending { return }
        if case .sent = phase, fetched.state == .executed { return }
        let differs = proposal != nil && proposal?.argsHash != fetched.argsHash
        if differs { editNote = nil }
        proposal = fetched
        guard fetched.state == .pending else {
            phase = .closed(fetched.state)
            return
        }
        phase = differs || phase == .changed ? .changed : .ready
        expireIfDue()
    }

    /// Takes the buttons away once the expiry time has passed.
    func expireIfDue() {
        guard canAct, let shown = proposal, now() >= shown.expires else { return }
        proposal?.state = .expired
        isEditing = false
        phase = .closed(.expired)
    }

    /// Reads the proposal again after `changed`. A pending proposal waits for a new tap.
    private func reloadAfterChange() async {
        do {
            let current = try await service.proposal(id: proposalId)
            proposal = current
            editNote = nil
            switch current.state {
            case .pending: phase = .changed
            case .expired: phase = .closed(.expired)
            default: phase = .answeredElsewhere
            }
        } catch {
            // Keep the old copy, but never leave it actionable: its hash is stale.
            phase = .loadFailed("This changed, and it didn't load again. Try again.")
        }
    }

    // MARK: Actions

    /// Sends the hash of the proposal on screen. A tap while a request is in flight does nothing.
    func approve() async {
        expireIfDue()
        guard canApprove, let shown = proposal else { return }
        begin("Sending…")
        do {
            let result = try await service.approve(id: shown.id, argsHash: shown.argsHash)
            proposal?.state = result
            phase = result == .executed ? .sent(at: ProdFormat.time(now())) : .closed(result)
        } catch let error as ProductivityError {
            await handle(error)
        } catch {
            // The request may or may not have reached the Mac. Do not offer another send.
            proposal?.state = .unknown
            phase = .closed(.unknown)
        }
    }

    private func begin(_ word: String) {
        generation += 1
        busyWord = word
        phase = .sending
    }

    func discard() async {
        expireIfDue()
        guard canAct, let id = proposal?.id else { return }
        begin("Discarding…")
        do {
            try await service.discard(id: id)
            proposal?.state = .discarded
            phase = .closed(.discarded)
        } catch let error as ProductivityError {
            await handle(error)
        } catch {
            phase = .actionFailed("This didn't discard. Try again.")
        }
    }

    /// Opens the editor on the text now shown.
    func beginEdit() {
        expireIfDue()
        guard canAct else { return }
        editBaseHash = proposal?.argsHash
        isEditing = true
    }

    /// Saves an edit as a new revision. The screen then still needs Approve.
    func saveEdit(_ arguments: [ProdProposal.Argument]) async {
        expireIfDue()
        guard canAct, let shown = proposal else {
            if phase != .sending { isEditing = false }
            return
        }
        // The text changed under the editor: the draft is from an older revision and is not saved.
        if let base = editBaseHash, base != shown.argsHash {
            editBaseHash = nil
            isEditing = false
            phase = .changed
            return
        }
        if arguments == shown.arguments {
            isEditing = false
            return
        }
        begin("Saving…")
        do {
            let edited = try await service.edit(id: shown.id, argsHash: shown.argsHash, arguments: arguments)
            proposal = edited
            isEditing = false
            editNote = "Edited. Revision \(edited.revision). Still needs Approve."
            phase = .ready
        } catch let error as ProductivityError {
            isEditing = false
            await handle(error)
        } catch {
            isEditing = false
            phase = .actionFailed("The edit didn't save. Try again.")
        }
    }

    private func handle(_ error: ProductivityError) async {
        switch error {
        case .changed:
            await reloadAfterChange()
        case .expired:
            proposal?.state = .expired
            phase = .closed(.expired)
        case .notFound:
            phase = .gone
        case .offline:
            phase = .offline
        case .alreadyDecided:
            phase = .answeredElsewhere
        default:
            phase = .actionFailed(error.message)
        }
    }
}
