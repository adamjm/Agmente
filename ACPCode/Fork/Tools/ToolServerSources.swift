import Foundation
import ACPClient

// The agenda part of one server's screen: use the server for tasks or for calendar (simplify-build-plan 6, D-180).
// The gateway proposes a read tool and shows what it would read. Nothing is stored until the owner chooses Use, which
// asks Face ID and signs the exact mapping with this iPhone's key. Leaving the screen stores nothing.

/// What the proposal sheet may offer. Pure, so the rules are tested without a view.
enum SourceProposalPolicy {
    /// Use is offered only for a proposal the owner can approve: the tool is set to Allow (so it has read something),
    /// the mapping has no problem, and its text still hashes to what the gateway sent.
    static func canUse(_ proposal: GatewaySourceProposal) -> Bool {
        !proposal.needsAllow && proposal.problems.isEmpty && !proposal.mappingText.isEmpty
            && GatewayDeviceSignature.contentHash(proposal.mappingText) == proposal.mappingHash
    }

    /// The sample, one line per row. The text came from a server, so it is plain text, cut to one line; a date shows
    /// in the gateway's zone when it reads as one.
    static func sampleLines(_ proposal: GatewaySourceProposal) -> [String] {
        proposal.sample.prefix(5).map { row in
            var parts = [ToolText.line(row.title)]
            if let when = row.start ?? row.due, !when.isEmpty {
                parts.append(dayText(when))
            }
            return parts.joined(separator: " · ")
        }
    }

    /// The extra things the server can do for tasks, in plain words.
    static func writesLines(_ proposal: GatewaySourceProposal) -> [String] {
        var lines: [String] = []
        if proposal.writesTaskAdd { lines.append("It can also add tasks here.") }
        if proposal.writesTaskDone { lines.append("It can also finish tasks here.") }
        return lines
    }

    /// The problems the gateway found, one line each, plain text.
    static func problemLines(_ proposal: GatewaySourceProposal) -> [String] {
        proposal.problems.map { ToolText.block($0) }.filter { !$0.isEmpty }
    }

    /// A date or time as the person reads it, or the text cut to one line when it does not read as one.
    static func dayText(_ text: String) -> String {
        if text.count == 10, let day = GatewayAgendaMapping.day(text, zone: ProdFormat.timeZone) {
            return ProdFormat.format(day, .dateTime.day().month(.abbreviated))
        }
        guard let date = GatewayProductivityService.date(text) else { return ToolText.line(text) }
        return ProdFormat.format(date, .dateTime.day().month(.abbreviated).hour().minute())
    }

    /// The name of a kind in the screen's words.
    static func word(_ kind: GatewaySourceKind) -> String {
        kind == .tasks ? "tasks" : "calendar"
    }
}

/// One server's agenda state and the proposal being reviewed. Calls go through `ToolsService` for the reads and through
/// the admin model for the signed use, so the screen's rules hold whichever service it was given.
@MainActor
final class ToolServerSourcesModel: ObservableObject {
    /// One proposal being reviewed, for one kind. `proposal` is nil while it is read.
    struct Review: Identifiable, Equatable {
        let kind: GatewaySourceKind
        var proposal: GatewaySourceProposal?
        var failure: String?
        /// A line from the model, such as "It changed since you saw it".
        var notice: String?
        var id: String { kind.rawValue }
    }

    /// Which kinds this server is used for, from the gateway. Nil until read, or when the gateway has no such answer.
    @Published private(set) var sources: GatewayAgendaSources?
    /// False when the gateway does not say which server is used for what (an older gateway): the screen shows nothing.
    @Published private(set) var supported = false
    @Published var review: Review?
    /// True while a proposal is read or a use is signed. Both buttons wait for it.
    @Published private(set) var isBusy = false
    /// A failure of "Stop using", in plain words.
    @Published var message: String?

    let serverId: String
    private let service: any ToolsService
    private let gate: any ProductivityGate
    /// Signs and sends the use. Injected so a test can see the calls and the refusals.
    private let signUse: (GatewaySourceKind, GatewaySourceProposal) async throws -> Void

    init(serverId: String, service: any ToolsService, gate: any ProductivityGate,
         signUse: @escaping (GatewaySourceKind, GatewaySourceProposal) async throws -> Void) {
        self.serverId = serverId
        self.service = service
        self.gate = gate
        self.signUse = signUse
    }

    /// True when this server is the one used for the kind.
    func isUsed(_ kind: GatewaySourceKind) -> Bool {
        switch kind {
        case .tasks: return sources?.tasksServerId == serverId
        case .events: return sources?.eventsServerId == serverId
        }
    }

    func load() async {
        do {
            let answer = try await service.agendaSources()
            sources = answer
            supported = answer != nil
        } catch {
            supported = false
        }
    }

    /// Opens the review for one kind and reads the proposal. Nothing is stored.
    func open(_ kind: GatewaySourceKind) async {
        message = nil
        review = Review(kind: kind, proposal: nil, failure: nil, notice: nil)
        await propose(kind)
    }

    /// Reads the proposal again for the kind under review.
    private func propose(_ kind: GatewaySourceKind) async {
        isBusy = true
        defer { isBusy = false }
        do {
            let proposal = try await service.sourceProposal(serverId: serverId, kind: kind)
            guard review?.kind == kind else { return }
            review?.proposal = proposal
            review?.failure = nil
        } catch {
            guard review?.kind == kind else { return }
            review?.proposal = nil
            review?.failure = Self.message(for: error)
        }
    }

    /// The refusals that mean the proposal on screen is out of date: the phone's own hash check, and the gateway's
    /// words for a tool or an answer that no longer matches what was proposed.
    private static let proposeAgain = ["changed", "tool_changed", "write_changed", "rule_off", "problems"]

    /// Stores the use after Face ID. A change since the owner saw the proposal proposes again, and says so.
    func use() async {
        guard !isBusy, let current = review, let proposal = current.proposal, SourceProposalPolicy.canUse(proposal) else { return }
        // Busy from here, so a second tap while Face ID is up asks nothing more.
        isBusy = true
        defer { isBusy = false }
        guard await gate.confirm(reason: "Use this server for \(SourceProposalPolicy.word(current.kind))") else { return }
        // Cancel, or a new read, while Face ID was up: what is now on screen was not approved.
        guard review == current else { return }
        do {
            try await signUse(current.kind, proposal)
            review = nil
            await load()
        } catch GatewayMCPAdminError.refused(_, _, let reason) where Self.proposeAgain.contains(reason ?? "") {
            review = Review(kind: current.kind, proposal: nil, failure: nil,
                            notice: "It changed since you saw it. This is the new version.")
            await propose(current.kind)
        } catch {
            review?.failure = Self.message(for: error)
        }
    }

    /// Stops using this server for one kind. Nothing is signed: it only takes a server away.
    func stop(_ kind: GatewaySourceKind) async {
        message = nil
        isBusy = true
        defer { isBusy = false }
        do {
            try await service.clearSource(serverId: serverId, kind: kind)
            await load()
        } catch {
            message = Self.message(for: error)
        }
    }

    /// A sentence for any error these calls throw. The gateway's own text is kept only where the screens already show it.
    static func message(for error: Error) -> String {
        if let admin = error as? GatewayMCPAdminError { return admin.sentence }
        if let productivity = error as? ProductivityError { return productivity.message }
        if let gatewayError = error as? GatewayProductivityError { return gatewayError.message }
        return "Something went wrong. Try again."
    }
}
