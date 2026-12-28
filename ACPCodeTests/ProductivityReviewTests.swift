import Foundation
import Testing
@testable import ACPCode

// Plan 6.3 "Review an action": ProposalReviewModel against SampleProductivityService.
// The stub forwards to the sample and records what Approve sent.

@MainActor
final class ReviewStubService: ProductivityService {
    let base: SampleProductivityService
    /// The hash of every approve call, in order.
    private(set) var approveHashes: [String] = []
    /// When set, approve and edit throw this instead of reaching the sample.
    var approveThrows: Error?
    /// Run while an approve is in flight.
    var duringApprove: (@MainActor () async -> Void)?
    /// Run once, after a proposal has been read but before it is returned.
    var duringProposal: (@MainActor () async -> Void)?

    init(base: SampleProductivityService) { self.base = base }

    func today() async throws -> ProdToday { try await base.today() }
    func upcoming() async throws -> [ProdDay] { try await base.upcoming() }
    func tasks() async throws -> [ProdTask] { try await base.tasks() }
    func pendingProposals() async throws -> [ProdProposal] { try await base.pendingProposals() }
    func proposal(id: String) async throws -> ProdProposal {
        let found = try await base.proposal(id: id)
        if let hook = duringProposal {
            duringProposal = nil
            await hook()
        }
        return found
    }

    func approve(id: String, argsHash: String) async throws -> ProdProposal.State {
        approveHashes.append(argsHash)
        // Yield so that a second tap can arrive while this request is in flight.
        await Task.yield()
        await duringApprove?()
        if let approveThrows { throw approveThrows }
        return try await base.approve(id: id, argsHash: argsHash)
    }

    func discard(id: String) async throws { try await base.discard(id: id) }

    func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal {
        if let approveThrows { throw approveThrows }
        return try await base.edit(id: id, argsHash: argsHash, arguments: arguments)
    }

    func addTask(title: String, clientId: UUID) async throws -> ProdTask { try await base.addTask(title: title, clientId: clientId) }
    func completeTask(id: String) async throws { try await base.completeTask(id: id) }
    func toolsServers() async throws -> [ToolsServer] { try await base.toolsServers() }
    func saveRules(serverId: String, tools: [ProdTool]) async throws { try await base.saveRules(serverId: serverId, tools: tools) }
    func setDefault(serverId: String, enabled: Bool) async throws -> Bool { enabled }
    func startSession(serverIds: [String], shell: Bool) async throws -> String { try await base.startSession(serverIds: serverIds, shell: shell) }
    func routines() async throws -> [ProdRoutine] { try await base.routines() }
    func routine(id: String) async throws -> ProdRoutine { try await base.routine(id: id) }
    func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine { try await base.saveRoutine(routine) }
    func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine { try await base.setRoutineEnabled(id: id, enabled: enabled) }
    func deleteRoutine(id: String) async throws { try await base.deleteRoutine(id: id) }
    func templates() async throws -> [ProdTemplate] { try await base.templates() }
    func draftRoutine(description: String) async throws -> ProdRoutine { try await base.draftRoutine(description: description) }
    func rehearse(routineId: String) async throws -> ProdRehearsal { try await base.rehearse(routineId: routineId) }
    func files(routineId: String) async throws -> ProdRoutineFiles { try await base.files(routineId: routineId) }
    func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles {
        try await base.saveFiles(routineId: routineId, currentVersion: currentVersion, agent: agent, skill: skill)
    }
}

@MainActor
struct ProductivityReviewTests {
    private func makeModel(_ proposalId: String = "p1") -> (ProposalReviewModel, ReviewStubService, SampleProductivityService) {
        let sample = SampleProductivityService(now: Date(timeIntervalSince1970: 1_800_000_000))
        let stub = ReviewStubService(base: sample)
        // A day before the sample's clock, so that no sample proposal has expired in any time zone.
        let model = ProposalReviewModel(service: stub, proposalId: proposalId, now: { Date(timeIntervalSince1970: 1_800_000_000 - 86_400) })
        return (model, stub, sample)
    }

    @Test func approveSendsTheHashOfTheTextOnScreen() async {
        let (model, stub, _) = makeModel()
        await model.load()
        #expect(model.proposal?.argsHash == "h1")
        await model.approve()
        #expect(stub.approveHashes == ["h1"])
        if case .sent(let at) = model.phase {
            #expect(!at.isEmpty)
        } else {
            Issue.record("expected .sent, got \(model.phase)")
        }
        #expect(model.proposal?.state == .executed)
    }

    @Test func everyArgumentIsRenderedMailFirstThenTheRest() async {
        let (model, _, _) = makeModel("p1")
        await model.load()
        let fields = model.fields
        #expect(fields.to == "priya.nair@example.com")
        #expect(fields.subject == "Re: Call this week")
        #expect(fields.body?.hasPrefix("Hi Priya") == true)
        #expect(fields.others.isEmpty)

        let (calendar, _, _) = makeModel("p2")
        await calendar.load()
        // Calendar has no To, Subject or Body, so all three arguments are listed.
        #expect(calendar.fields.to == nil)
        #expect(calendar.fields.others.map(\.key) == ["Event", "New start", "Invites"])
    }

    @Test func emptyArgumentsAreNotListed() {
        let fields = ProposalReviewModel.fields(for: [
            .init(key: "To", value: "a@example.com"),
            .init(key: "Cc", value: "   "),
            .init(key: "Attachment", value: "report.pdf")
        ])
        #expect(fields.to == "a@example.com")
        #expect(fields.others.map(\.key) == ["Attachment"])
    }

    @Test func doubleTapSendsOnce() async {
        let (model, stub, _) = makeModel()
        await model.load()
        let first = Task { await model.approve() }
        let second = Task { await model.approve() }
        await first.value
        await second.value
        #expect(stub.approveHashes == ["h1"])
    }

    @Test func editMakesANewRevisionThatStillNeedsApprove() async {
        let (model, stub, sample) = makeModel()
        await model.load()
        var arguments = model.proposal?.arguments ?? []
        arguments[2].value = "Hi Priya, Thursday 15:00 instead.\n\nThanks"

        await model.saveEdit(arguments)
        #expect(model.proposal?.revision == 2)
        #expect(model.phase == .ready)
        #expect(model.proposal?.state == .pending)
        #expect(model.editNote?.contains("Still needs Approve") == true)
        #expect(stub.approveHashes.isEmpty)

        await model.approve()
        #expect(stub.approveHashes == ["p1-r2"])
        #expect((try? await sample.proposal(id: "p1").state) == .executed)
    }

    @Test func changedShowsTheNewTextAndWaitsForAnotherTap() async throws {
        let (model, stub, sample) = makeModel()
        await model.load()

        // Another device edits the proposal after this one was read.
        _ = try await sample.edit(id: "p1", argsHash: "h1", arguments: model.proposal?.arguments ?? [])

        await model.approve()
        #expect(stub.approveHashes == ["h1"])
        #expect(model.phase == .changed)
        #expect(model.proposal?.argsHash == "p1-r2")
        #expect(model.notice == "This changed. Read it again.")
        // Nothing was approved on the reload. The proposal is still pending.
        #expect(stub.approveHashes.count == 1)
        #expect((try await sample.proposal(id: "p1")).state == .pending)

        await model.approve()
        #expect(stub.approveHashes == ["h1", "p1-r2"])
        #expect(model.proposal?.state == .executed)
    }

    @Test func expiredRemovesTheButtons() async {
        let (model, stub, _) = makeModel()
        await model.load()
        stub.approveThrows = ProductivityError.expired
        await model.approve()
        #expect(model.phase == .closed(.expired))
        #expect(model.canAct == false)
        #expect(model.notice == "Expired. Nothing was sent.")
    }

    @Test func offlineIsReadOnlyAndKeepsTheProposal() async {
        let (model, stub, _) = makeModel()
        await model.load()
        stub.approveThrows = ProductivityError.offline
        await model.approve()
        #expect(model.phase == .offline)
        #expect(model.proposal != nil)
        #expect(model.canAct == false)
        await model.approve()
        #expect(stub.approveHashes.count == 1)
    }

    @Test func aGenericFailureLeavesTheSendInDoubtAndOffersNoSecondSend() async {
        let (model, stub, _) = makeModel()
        await model.load()
        stub.approveThrows = URLError(.timedOut)
        await model.approve()
        #expect(model.phase == .closed(.unknown))
        #expect(model.canAct == false)
        await model.approve()
        #expect(stub.approveHashes.count == 1)
    }

    @Test func discardNeedsNoConfirmationAndCloses() async {
        let (model, _, sample) = makeModel()
        await model.load()
        await model.discard()
        #expect(model.phase == .closed(.discarded))
        #expect((try? await sample.proposal(id: "p1").state) == .discarded)
    }

    @Test func missingProposalShowsGone() async {
        let (model, _, _) = makeModel("nope")
        await model.load()
        #expect(model.phase == .gone)
        #expect(model.proposal == nil)
    }

    @Test func approveLabelNamesTheRecipient() async {
        let (model, _, _) = makeModel()
        await model.load()
        #expect(model.approveTitle == "Send reply")
        #expect(model.approveAccessibilityLabel == "Send reply to priya.nair@example.com")
    }

    @Test func reloadDuringSendDoesNotTurnTheButtonsBackOn() async {
        let (model, stub, _) = makeModel()
        await model.load()
        stub.duringApprove = {
            stub.duringApprove = nil
            await model.load()
            #expect(model.phase == .sending)
            #expect(model.canAct == false)
            await model.approve()
        }
        await model.approve()
        #expect(stub.approveHashes == ["h1"])
    }

    @Test func aLoadThatReturnsAfterAnApproveIsDropped() async {
        let (model, stub, _) = makeModel()
        await model.load()
        // The reload reads "pending", then the person approves before it returns.
        stub.duringProposal = { await model.approve() }
        await model.load()
        #expect(model.proposal?.state == .executed)
        #expect(model.canAct == false)
        await model.approve()
        #expect(stub.approveHashes == ["h1"])
    }

    @Test func aReloadWithNewTextSaysItChanged() async throws {
        let (model, _, sample) = makeModel()
        await model.load()
        _ = try await sample.edit(id: "p1", argsHash: "h1", arguments: [.init(key: "To", value: "other@example.com")])
        await model.load()
        #expect(model.phase == .changed)
        #expect(model.fields.to == "other@example.com")
    }

    @Test func aDraftFromOlderTextIsNotSaved() async throws {
        let (model, _, sample) = makeModel()
        await model.load()
        model.beginEdit()
        var draft = model.proposal?.arguments ?? []
        draft[2].value = "My edit"
        _ = try await sample.edit(id: "p1", argsHash: "h1", arguments: [.init(key: "To", value: "other@example.com")])
        await model.load()

        await model.saveEdit(draft)
        let stored = try await sample.proposal(id: "p1")
        #expect(stored.revision == 2)
        #expect(stored.arguments.map(\.value) == ["other@example.com"])
        #expect(model.phase == .changed)
        #expect(model.isEditing == false)
    }

    @Test func expiryWhileOnScreenStopsEveryAction() async throws {
        let sample = SampleProductivityService(now: Date(timeIntervalSince1970: 1_800_000_000))
        let stub = ReviewStubService(base: sample)
        let expires = try await sample.proposal(id: "p1").expires
        var clock = expires.addingTimeInterval(-60)
        let model = ProposalReviewModel(service: stub, proposalId: "p1", now: { clock })
        await model.load()
        #expect(model.canAct)

        clock = expires
        await model.approve()
        await model.discard()
        #expect(stub.approveHashes.isEmpty)
        #expect(model.phase == .closed(.expired))
        #expect((try await sample.proposal(id: "p1")).state == .pending)
    }

    @Test func aDoubtfulSendStaysClosedAfterAReload() async {
        let (model, stub, _) = makeModel()
        await model.load()
        stub.approveThrows = URLError(.timedOut)
        await model.approve()
        await model.load()
        #expect(model.phase == .closed(.unknown))
        #expect(model.canAct == false)
    }

    @Test func invisibleAndReorderingCharactersAreShown() {
        #expect(ProposalReviewModel.visible("pay\u{202E}fdp.exe") == "pay⟨U+202E⟩fdp.exe")
        #expect(ProposalReviewModel.visible("a\u{200B}b\u{E0041}") == "a⟨U+200B⟩b⟨U+E0041⟩")
        #expect(ProposalReviewModel.visible("x\u{0}y\rz") == "x⟨U+0000⟩y⟨U+000D⟩z")
        let ordinary = "Hi,\r\nSee you 👩\u{200D}💻 ❤️ café\n\tThanks"
        #expect(ProposalReviewModel.visible(ordinary) == ordinary)
        // An argument that is only invisible characters is still listed.
        #expect(ProposalReviewModel.fields(for: [.init(key: "Bcc", value: "\u{200B}")]).others.map(\.key) == ["Bcc"])
    }

    @Test func lookAlikeAddressesAreWarnedAbout() async throws {
        let (model, _, sample) = makeModel()
        await model.load()
        #expect(model.warnings.isEmpty)
        // Cyrillic "а" in the domain.
        _ = try await sample.edit(id: "p1", argsHash: "h1", arguments: [.init(key: "To", value: "priya@ex\u{0430}mple.com")])
        await model.load()
        #expect(model.warnings.count == 1)
        #expect(model.warnings.first?.hasPrefix("To has letters") == true)
    }
}
