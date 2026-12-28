import XCTest
import ACPClient
@testable import ACPCode

/// The gateway's own task list, the calendar line, and the use of a server for tasks or calendar from its Tools screen
/// (simplify-build-plan 6, D-180). Each rule is checked on values, with no gateway.
@MainActor
final class AgendaOwnListTests: XCTestCase {
    private var now: Date!
    private let serverId = String(repeating: "a", count: 32)

    override func setUp() async throws {
        try await super.setUp()
        now = Calendar.current.date(bySettingHour: 10, minute: 0, second: 0, of: Date())!
    }

    private func tasksModel(_ service: FlakyProductivityService) -> TasksModel {
        TasksModel(service: service, queue: PendingTaskQueue(), now: { self.now })
    }

    // MARK: Rules

    func testTasksAreReadyWhenTheGatewayCanAddHasTasksOrHasAMapping() {
        XCTAssertFalse(AgendaSourceRules.tasksReady(configured: false, canAddTask: false, hasTasks: false),
                       "an older gateway with nothing mapped")
        XCTAssertTrue(AgendaSourceRules.tasksReady(configured: false, canAddTask: true, hasTasks: false),
                      "the gateway's own list takes new tasks with no server")
        XCTAssertTrue(AgendaSourceRules.tasksReady(configured: true, canAddTask: false, hasTasks: false))
        XCTAssertTrue(AgendaSourceRules.tasksReady(configured: false, canAddTask: false, hasTasks: true),
                      "a full own list still shows as tasks")
    }

    func testOwnTasksAreToldApartByTheirListId() {
        XCTAssertTrue(AgendaSourceRules.isOwnTask("gateway/t1"))
        XCTAssertFalse(AgendaSourceRules.isOwnTask(serverId + "/t1"))
        XCTAssertFalse(AgendaSourceRules.isOwnTask("gatewayx/t1"))
    }

    func testASourceNameIsShownOnlyWhenBothKindsOfTaskAreThere() {
        let own = ProdTask(id: "gateway/1", title: "Own")
        let other = ProdTask(id: serverId + "/2", title: "Server")
        let source = GatewayAgendaSource(serverId: serverId, name: "Reminders", kind: "tasks", ok: true,
                                         errorCode: nil, fetchedAt: nil, truncated: false)
        let named = GatewayAgendaMapping.namingSources([own, other], sources: [source])
        XCTAssertEqual(named.map(\.sourceName), [AgendaSourceRules.ownListName, "Reminders"])
        XCTAssertNil(GatewayAgendaMapping.namingSources([own], sources: [source]).first?.sourceName)
        XCTAssertNil(GatewayAgendaMapping.namingSources([other], sources: [source]).first?.sourceName)
    }

    // MARK: Tasks without a server

    /// The service of a fresh gateway: no server mapped, and tasks can be added to its own list.
    private func freshGateway() -> FlakyProductivityService {
        let service = FlakyProductivityService(now: now)
        service.configuredOverride = false
        service.canAddOverride = true
        return service
    }

    func testTasksWorkOnAFreshGatewayWithNoServer() async {
        let service = freshGateway()
        let model = tasksModel(service)
        await model.load()

        XCTAssertTrue(model.tasksReady)
        await model.add(title: "Pay the bill")
        XCTAssertEqual(service.addCalls, 1)
        XCTAssertTrue(model.tasks.contains { $0.title == "Pay the bill" })
    }

    func testAnOlderGatewayWithNoMappedServerCannotAddTasks() async {
        let service = FlakyProductivityService(now: now)
        service.configuredOverride = false
        service.canAddOverride = false
        // Nothing is listed either: listed tasks would say tasks work.
        service.listsNoTasks = true
        let model = tasksModel(service)
        await model.load()

        XCTAssertFalse(model.tasksReady)
        await model.add(title: "Pay the bill")
        XCTAssertEqual(service.addCalls, 0, "an older gateway with nothing mapped gets no task write")
    }

    private func finishOwnTask(_ service: FlakyProductivityService) async throws -> TasksModel {
        service.extraTasks = [ProdTask(id: "gateway/t9", title: "Pay", section: .today)]
        let model = tasksModel(service)
        await model.load()
        let task = try XCTUnwrap(model.tasks.first { $0.id == "gateway/t9" })
        await model.complete(task)
        XCTAssertEqual(model.undoable?.id, "gateway/t9")
        return model
    }

    func testFinishingAnOwnTaskOffersUndoAndUndoReopensIt() async throws {
        let service = freshGateway()
        let model = try await finishOwnTask(service)
        XCTAssertNotNil(model.tasks.first { $0.id == "gateway/t9" }?.doneAt)

        await model.undo()
        XCTAssertEqual(service.undoCalls, 1)
        XCTAssertNil(model.undoable)
        XCTAssertNil(model.tasks.first { $0.id == "gateway/t9" }?.doneAt)
    }

    func testTwoTapsOnUndoSendOneUndo() async throws {
        let service = freshGateway()
        let model = try await finishOwnTask(service)

        async let first: Void = model.undo()
        async let second: Void = model.undo()
        _ = await (first, second)

        XCTAssertEqual(service.undoCalls, 1)
    }

    func testUndoAfterARefreshThatDroppedTheDoneTaskListsItAgain() async throws {
        let service = freshGateway()
        service.dropsDoneTasks = true
        let model = try await finishOwnTask(service)
        await model.load()
        XCTAssertNil(model.tasks.first { $0.id == "gateway/t9" })

        await model.undo()

        XCTAssertNotNil(model.tasks.first { $0.id == "gateway/t9" }, "a reopened task is shown again")
    }

    func testUndoThatCannotBeSentSaysSo() async throws {
        let service = freshGateway()
        let model = try await finishOwnTask(service)
        service.offline = true

        await model.undo()

        XCTAssertTrue(model.isOffline)
        XCTAssertEqual(model.actionMessage, TasksModel.undoUnknownText)
    }

    func testUndoOfATaskThatIsGoneSaysSoAndReadsTheListAgain() async throws {
        let service = freshGateway()
        let model = try await finishOwnTask(service)
        service.undoError = ProductivityError.notFound
        service.extraTasks = []

        await model.undo()

        XCTAssertEqual(model.actionMessage, ProductivityError.notFound.message)
        XCTAssertNil(model.tasks.first { $0.id == "gateway/t9" }, "the row for a task that is gone goes too")
    }

    func testFinishingAServersTaskOffersNoUndo() async throws {
        let service = FlakyProductivityService(now: now)
        let model = tasksModel(service)
        await model.load()
        let task = try XCTUnwrap(model.tasks.first { $0.id == "t1" })

        await model.complete(task)
        XCTAssertNil(model.undoable, "a server's task cannot be reopened from the phone")
    }

    // MARK: Use of a server

    private func proposal(problems: [String] = [], needsAllow: Bool = false, text: String = "{\"title\":\"subject\"}",
                          hashOverride: String? = nil,
                          sample: [GatewaySourceSample] = [GatewaySourceSample(title: "Pay", start: nil, due: nil)]) -> GatewaySourceProposal {
        GatewaySourceProposal(tool: "list_tasks", needsAllow: needsAllow, mappingText: text,
                              mappingHash: hashOverride ?? GatewayDeviceSignature.contentHash(text), sample: sample,
                              problems: problems, writesTaskAdd: true, writesTaskDone: false)
    }

    func testOnlyAnAllowedProposalWithNoProblemsCanBeUsed() {
        XCTAssertTrue(SourceProposalPolicy.canUse(proposal()))
        XCTAssertFalse(SourceProposalPolicy.canUse(proposal(needsAllow: true)))
        XCTAssertFalse(SourceProposalPolicy.canUse(proposal(problems: ["No due date was found."])))
        XCTAssertFalse(SourceProposalPolicy.canUse(proposal(hashOverride: String(repeating: "0", count: 64))))
        XCTAssertFalse(SourceProposalPolicy.canUse(proposal(text: "")))
    }

    func testTheSampleIsAtMostFiveOneLineRowsOfPlainText() {
        let rows = (1...7).map { GatewaySourceSample(title: "Line one\nLine two \($0)", start: nil, due: nil) }
        let lines = SourceProposalPolicy.sampleLines(proposal(sample: rows))
        XCTAssertEqual(lines.count, 5)
        XCTAssertTrue(lines.allSatisfy { !$0.contains("\n") })
    }

    /// A shared box so a closure can record calls without capturing a mutable variable.
    private final class SignBox {
        var kinds: [GatewaySourceKind] = []
    }

    private func model(_ tools: SourcesToolsService, box: SignBox, gate: any ProductivityGate = OpenProductivityGate(),
                       signError: Error? = nil) -> ToolServerSourcesModel {
        ToolServerSourcesModel(serverId: serverId, service: tools, gate: gate, signUse: { kind, _ in
            if let signError { throw signError }
            box.kinds.append(kind)
        })
    }

    func testOpeningAUseReadsTheProposalAndStoresNothing() async {
        let tools = SourcesToolsService()
        tools.proposals = [proposal()]
        let box = SignBox()
        let model = model(tools, box: box)

        await model.open(.tasks)

        XCTAssertEqual(model.review?.proposal?.tool, "list_tasks")
        XCTAssertEqual(tools.proposeCalls, [.tasks])
        XCTAssertTrue(box.kinds.isEmpty, "reading a proposal signs nothing")
        XCTAssertTrue(tools.clearCalls.isEmpty)
    }

    func testUseSignsOnceAfterTheGateAndClosesTheReview() async {
        let tools = SourcesToolsService()
        tools.proposals = [proposal()]
        let box = SignBox()
        let model = model(tools, box: box)
        await model.open(.tasks)

        await model.use()

        XCTAssertEqual(box.kinds, [.tasks])
        XCTAssertNil(model.review)
    }

    func testAGateThatSaysNoSignsNothing() async {
        let tools = SourcesToolsService()
        tools.proposals = [proposal()]
        let box = SignBox()
        let model = model(tools, box: box, gate: FakeGate(answer: false))
        await model.open(.tasks)

        await model.use()

        XCTAssertTrue(box.kinds.isEmpty)
        XCTAssertNotNil(model.review, "the review stays open so the owner can try again")
    }

    func testAProposalThatCannotBeUsedIsNeverSigned() async {
        let tools = SourcesToolsService()
        tools.proposals = [proposal(problems: ["No due date was found."])]
        let box = SignBox()
        let model = model(tools, box: box)
        await model.open(.tasks)

        await model.use()

        XCTAssertTrue(box.kinds.isEmpty)
    }

    func testAChangedProposalIsReadAgainAndSaysSo() async {
        let tools = SourcesToolsService()
        tools.proposals = [proposal(text: "{\"a\":1}"), proposal(text: "{\"a\":2}")]
        let box = SignBox()
        let model = model(tools, box: box, signError: GatewayMCPAdminError.refused(code: -32001, message: "", reason: "changed"))
        await model.open(.tasks)

        await model.use()

        XCTAssertEqual(tools.proposeCalls, [.tasks, .tasks], "the proposal is read again")
        XCTAssertEqual(model.review?.proposal?.mappingText, "{\"a\":2}")
        XCTAssertEqual(model.review?.notice, "It changed since you saw it. This is the new version.")
    }

    func testARefusalForAToolOrAnswerThatChangedReadsTheProposalAgain() async {
        for reason in ["tool_changed", "write_changed", "rule_off", "problems"] {
            let tools = SourcesToolsService()
            tools.proposals = [proposal(text: "{\"a\":1}"), proposal(text: "{\"a\":2}")]
            let box = SignBox()
            let model = model(tools, box: box, signError: GatewayMCPAdminError.refused(code: -32001, message: "", reason: reason))
            await model.open(.tasks)

            await model.use()

            XCTAssertEqual(model.review?.proposal?.mappingText, "{\"a\":2}", reason)
            XCTAssertEqual(model.review?.notice, "It changed since you saw it. This is the new version.", reason)
        }
    }

    func testADayWithNoTimeIsShownAsADayNotAsItsWireText() {
        let lines = SourceProposalPolicy.sampleLines(proposal(sample: [GatewaySourceSample(title: "Pay", start: nil, due: "2026-12-30")]))
        XCTAssertFalse(lines[0].contains("2026-12-30"), lines[0])
        XCTAssertTrue(lines[0].contains("30"), lines[0])
    }

    /// Face ID is one question. While it is up, the button does nothing more.
    func testASecondUseWhileFaceIDIsUpSignsOnce() async {
        let tools = SourcesToolsService()
        tools.proposals = [proposal()]
        let box = SignBox()
        let gate = HeldGate()
        let model = model(tools, box: box, gate: gate)
        await model.open(.tasks)

        let first = Task { await model.use() }
        await gate.waitUntilAsked()
        XCTAssertTrue(model.isBusy, "Use is off while Face ID is up")
        let second = Task { await model.use() }
        for _ in 0..<20 { await Task.yield() }
        gate.answer(true)
        await first.value
        await second.value

        XCTAssertEqual(gate.asked, 1)
        XCTAssertEqual(box.kinds, [.tasks])
    }

    func testClosingTheReviewDuringFaceIDSignsNothing() async {
        let tools = SourcesToolsService()
        tools.proposals = [proposal()]
        let box = SignBox()
        let gate = HeldGate()
        let model = model(tools, box: box, gate: gate)
        await model.open(.tasks)

        let use = Task { await model.use() }
        await gate.waitUntilAsked()
        model.review = nil // Cancel on the sheet
        gate.answer(true)
        await use.value

        XCTAssertTrue(box.kinds.isEmpty, "a closed review is not signed")
    }

    func testAServerWithoutAnAnswerShowsNoAgendaRows() async {
        let tools = SourcesToolsService()
        tools.sources = nil
        let model = model(tools, box: SignBox())
        await model.load()
        XCTAssertFalse(model.supported)
    }

    func testStopUsingTakesTheServerAwayWithoutSigning() async {
        let tools = SourcesToolsService()
        tools.sources = GatewayAgendaSources(tasksServerId: serverId, eventsServerId: nil)
        let box = SignBox()
        let model = model(tools, box: box)
        await model.load()
        XCTAssertTrue(model.isUsed(.tasks))

        await model.stop(.tasks)

        XCTAssertEqual(tools.clearCalls, [.tasks])
        XCTAssertFalse(model.isUsed(.tasks))
        XCTAssertTrue(box.kinds.isEmpty)
    }
}

/// A tools service with the source calls scripted. Other calls are unused by these tests.
@MainActor
private final class SourcesToolsService: ToolsService {
    var sources: GatewayAgendaSources?
    var proposals: [GatewaySourceProposal] = []
    private(set) var proposeCalls: [GatewaySourceKind] = []
    private(set) var clearCalls: [GatewaySourceKind] = []

    func toolsServers() async throws -> [ToolsServer] { [] }
    func saveRules(serverId: String, tools: [ProdTool]) async throws {}
    func setDefault(serverId: String, enabled: Bool) async throws -> Bool { enabled }

    func agendaSources() async throws -> GatewayAgendaSources? { sources }

    func sourceProposal(serverId: String, kind: GatewaySourceKind) async throws -> GatewaySourceProposal {
        proposeCalls.append(kind)
        guard !proposals.isEmpty else { throw ProductivityError.unavailable }
        return proposals.count > 1 ? proposals.removeFirst() : proposals[0]
    }

    func clearSource(serverId: String, kind: GatewaySourceKind) async throws {
        clearCalls.append(kind)
        sources = GatewayAgendaSources(
            tasksServerId: kind == .tasks ? nil : sources?.tasksServerId,
            eventsServerId: kind == .events ? nil : sources?.eventsServerId
        )
    }
}

/// Holds the answer until the test gives one, so a test can act while "Face ID" is up.
@MainActor
private final class HeldGate: ProductivityGate {
    private(set) var asked = 0
    private var waiting: [CheckedContinuation<Bool, Never>] = []

    func confirm(reason: String) async -> Bool {
        asked += 1
        return await withCheckedContinuation { waiting.append($0) }
    }

    func waitUntilAsked() async {
        while waiting.isEmpty { await Task.yield() }
    }

    func answer(_ value: Bool) {
        let all = waiting
        waiting = []
        all.forEach { $0.resume(returning: value) }
    }
}
