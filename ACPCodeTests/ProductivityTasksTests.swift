import XCTest
@testable import ACPCode

/// Tasks screen, pending queue and the offline cache (docs/design/productivity-area-plan.md 6.4 and 6.5).
@MainActor
final class ProductivityTasksTests: XCTestCase {
    private var directory: URL!
    private var now: Date!

    override func setUp() async throws {
        try await super.setUp()
        directory = FileManager.default.temporaryDirectory.appendingPathComponent("prod-tests-\(UUID().uuidString)", isDirectory: true)
        now = Calendar.current.date(bySettingHour: 10, minute: 0, second: 0, of: Date())!
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
        try await super.tearDown()
    }

    private func makeCache(now clock: @escaping () -> Date = { Date() }) -> ProductivityCache {
        ProductivityCache(directory: directory, now: clock)
    }

    private func makeQueueFile() -> URL {
        directory.appendingPathComponent("queue.json")
    }

    // MARK: - Tasks model

    func testGroupsFollowTheGatewaySectionOrder() async throws {
        let service = FlakyProductivityService(now: now)
        let model = TasksModel(service: service, now: { self.now })
        await model.load()

        XCTAssertEqual(model.state, .loaded)
        XCTAssertEqual(model.groups.map { $0.section }, [.today, .week, .later])
        XCTAssertEqual(model.groups.first { $0.section == .today }?.tasks.count, 3)
    }

    func testOpenCountIgnoresDoneTasks() async throws {
        let service = FlakyProductivityService(now: now)
        let model = TasksModel(service: service, now: { self.now })
        await model.load()

        // The sample has five tasks, one of them done.
        XCTAssertEqual(model.openCount, 4)
    }

    func testTaskDoneEarlierThanTodayIsNotListed() async throws {
        let service = FlakyProductivityService(now: now)
        let yesterday = Calendar.current.date(byAdding: .day, value: -1, to: now)!
        service.extraTasks = [ProdTask(id: "old", title: "Old", doneAt: yesterday, section: .today)]
        let model = TasksModel(service: service, now: { self.now })
        await model.load()

        let listedIds: [String] = model.groups.flatMap { $0.tasks }.map { $0.id }
        XCTAssertFalse(listedIds.contains("old"))
        XCTAssertEqual(model.openCount, 4)
    }

    func testAddPutsTheNewTaskFirstInItsSection() async throws {
        let service = FlakyProductivityService(now: now)
        let model = TasksModel(service: service, now: { self.now })
        await model.load()
        let before = model.tasks.count

        await model.add(title: "  Buy milk  ")

        XCTAssertEqual(model.tasks.count, before + 1)
        XCTAssertEqual(model.tasks.first?.title, "Buy milk")
        XCTAssertEqual(service.addCalls, 1)
    }

    func testEmptyTitleIsNotAdded() async throws {
        let service = FlakyProductivityService(now: now)
        let model = TasksModel(service: service, now: { self.now })
        await model.load()

        await model.add(title: "   ")

        XCTAssertEqual(service.addCalls, 0)
    }

    func testCompleteMarksTheTaskDone() async throws {
        let service = FlakyProductivityService(now: now)
        let model = TasksModel(service: service, now: { self.now })
        await model.load()
        let open = model.openCount
        let task = try XCTUnwrap(model.tasks.first { $0.id == "t1" })

        await model.complete(task)

        XCTAssertEqual(model.openCount, open - 1)
        XCTAssertNotNil(model.tasks.first { $0.id == "t1" }?.doneAt)
    }

    func testDetailShowsDoneTimeNoteOriginOrNoDate() async throws {
        let service = FlakyProductivityService(now: now)
        let model = TasksModel(service: service, now: { self.now })
        await model.load()

        let renew = try XCTUnwrap(model.tasks.first { $0.id == "t1" })
        XCTAssertEqual(model.detail(for: renew), "Best before 11:00")

        let sort = try XCTUnwrap(model.tasks.first { $0.id == "t5" })
        XCTAssertEqual(model.detail(for: sort), "No date")

        let done = try XCTUnwrap(model.tasks.first { $0.id == "t3" })
        XCTAssertTrue(model.detail(for: done).hasPrefix("Done at "))
    }

    func testPendingTaskProposalsAreListedAsNeedingApproval() async throws {
        let service = FlakyProductivityService(now: now)
        let model = TasksModel(service: service, now: { self.now })
        await model.load()

        // The sample has one pending proposal of kind "task" and two of other kinds.
        XCTAssertEqual(model.pendingTaskProposals.map { $0.id }, ["p3"])
    }

    func testOfflineShowsCacheQueuesAddsAndDisablesDone() async throws {
        let cache = makeCache(now: { self.now })
        let online = FlakyProductivityService(now: now)
        let warm = TasksModel(service: online, cache: cache, serverId: "server-1", now: { self.now })
        await warm.load()
        XCTAssertNotNil(cache.load(serverId: "server-1"))

        let service = FlakyProductivityService(now: now)
        service.offline = true
        let model = TasksModel(service: service, queue: PendingTaskQueue(now: { self.now }),
                               cache: cache, serverId: "server-1", now: { self.now })
        await model.load()

        XCTAssertTrue(model.isOffline)
        XCTAssertEqual(model.tasks.count, warm.tasks.count)
        XCTAssertNotNil(model.lastAnswered)

        await model.add(title: "Call the bank")
        XCTAssertEqual(model.queuedItems.map { $0.title }, ["Call the bank"])
        XCTAssertEqual(service.addCalls, 0)

        let task = try XCTUnwrap(model.tasks.first { $0.id == "t1" })
        await model.complete(task)
        XCTAssertNil(model.tasks.first { $0.id == "t1" }?.doneAt)
        XCTAssertEqual(service.completeCalls, 0)
    }

    func testAddThatLosesTheConnectionIsQueuedWithItsClientId() async throws {
        let service = FlakyProductivityService(now: now)
        service.failAddAsOffline = true
        let queue = PendingTaskQueue(now: { self.now })
        let model = TasksModel(service: service, queue: queue, now: { self.now })
        await model.load()

        await model.add(title: "Post the letter")

        XCTAssertTrue(model.isOffline)
        XCTAssertEqual(queue.items.map { $0.title }, ["Post the letter"])
    }

    func testRefusedAddIsNotQueued() async throws {
        let service = FlakyProductivityService(now: now)
        service.refuseAdd = true
        let queue = PendingTaskQueue(now: { self.now })
        let model = TasksModel(service: service, queue: queue, now: { self.now })
        await model.load()

        await model.add(title: "Something")

        XCTAssertTrue(queue.items.isEmpty)
        XCTAssertEqual(model.actionMessage, ProductivityError.changed.message)
    }

    // MARK: - Queue

    func testQueuedTasksAreSentOnceOnReconnect() async throws {
        let service = FlakyProductivityService(now: now)
        service.offline = true
        let queue = PendingTaskQueue(now: { self.now })
        let model = TasksModel(service: service, queue: queue, now: { self.now })
        await model.load()
        await model.add(title: "Renew insurance")
        XCTAssertEqual(queue.items.count, 1)

        service.offline = false
        await model.load()
        XCTAssertTrue(queue.items.isEmpty)
        XCTAssertEqual(service.addCalls, 1)
        XCTAssertTrue(model.tasks.contains { $0.title == "Renew insurance" })

        // A second reconnect does not send it again.
        await model.load()
        XCTAssertEqual(service.addCalls, 1)
    }

    func testFlushStopsAtAConnectionErrorAndKeepsTheRest() async throws {
        let service = FlakyProductivityService(now: now)
        let queue = PendingTaskQueue(now: { self.now })
        queue.enqueue(title: "One")
        queue.enqueue(title: "Two")

        service.offline = true
        let outcome = await queue.flush(service)

        XCTAssertTrue(outcome.offline)
        XCTAssertEqual(outcome.sent, 0)
        XCTAssertEqual(queue.items.map { $0.title }, ["One", "Two"])
    }

    func testRefusedQueueItemKeepsItsReasonAndIsNotResent() async throws {
        let service = FlakyProductivityService(now: now)
        service.refuseAdd = true
        let queue = PendingTaskQueue(now: { self.now })
        queue.enqueue(title: "Refused")

        let first = await queue.flush(service)
        let second = await queue.flush(service)

        XCTAssertEqual(first.refused, 1)
        XCTAssertEqual(second.refused, 0)
        XCTAssertEqual(service.addCalls, 1)
        XCTAssertEqual(queue.items.first?.refusal, ProductivityError.changed.message)
    }

    func testQueueSurvivesARestartFromItsFile() throws {
        let file = makeQueueFile()
        let first = PendingTaskQueue(fileURL: file, now: { self.now })
        first.enqueue(title: "Kept")

        let second = PendingTaskQueue(fileURL: file, now: { self.now })
        XCTAssertEqual(second.items.map { $0.title }, ["Kept"])
    }

    func testTwoFlushesAtOnceSendEachTaskOnce() async throws {
        let service = FlakyProductivityService(now: now)
        service.slowAdd = true
        let queue = PendingTaskQueue(now: { self.now })
        queue.enqueue(title: "One")
        queue.enqueue(title: "Two")

        async let first = queue.flush(service)
        async let second = queue.flush(service)
        _ = await (first, second)

        XCTAssertEqual(service.addCalls, 2)
        XCTAssertTrue(queue.items.isEmpty)
    }

    func testSentTaskStaysSentAfterARelaunch() async throws {
        let service = FlakyProductivityService(now: now)
        let file = makeQueueFile()
        PendingTaskQueue(fileURL: file, now: { self.now }).enqueue(title: "Once")

        _ = await PendingTaskQueue(fileURL: file, now: { self.now }).flush(service)
        _ = await PendingTaskQueue(fileURL: file, now: { self.now }).flush(service)

        XCTAssertEqual(service.addCalls, 1)
    }

    func testAQueueFileThatCannotBeReadIsNotOverwritten() throws {
        let file = makeQueueFile()
        PendingTaskQueue(fileURL: file, now: { self.now }).enqueue(title: "Old")
        try FileManager.default.setAttributes([.posixPermissions: 0], ofItemAtPath: file.path)
        let locked = PendingTaskQueue(fileURL: file, now: { self.now })
        locked.enqueue(title: "While locked")

        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: file.path)
        locked.enqueue(title: "After")

        let reopened = PendingTaskQueue(fileURL: file, now: { self.now })
        XCTAssertEqual(reopened.items.map { $0.title }, ["Old", "While locked", "After"])
    }

    func testLoadStaysOfflineWhenTheQueueCannotBeSent() async throws {
        let service = FlakyProductivityService(now: now)
        service.failAddAsOffline = true
        let queue = PendingTaskQueue(now: { self.now })
        queue.enqueue(title: "Waiting")
        let model = TasksModel(service: service, queue: queue, now: { self.now })

        await model.load()

        XCTAssertTrue(model.isOffline)
        XCTAssertEqual(queue.items.count, 1)
    }

    func testDoubleTapOnDoneSendsOnce() async throws {
        let service = FlakyProductivityService(now: now)
        service.slowComplete = true
        let model = TasksModel(service: service, now: { self.now })
        await model.load()
        let task = try XCTUnwrap(model.tasks.first { $0.id == "t1" })

        async let first: Void = model.complete(task)
        async let second: Void = model.complete(task)
        _ = await (first, second)

        XCTAssertEqual(service.completeCalls, 1)
    }

    // MARK: - Cache

    func testOldTodayIsDroppedEvenWhenTheFileWasSavedAgain() throws {
        let cache = makeCache(now: { self.now })
        let old = now.addingTimeInterval(-8 * 24 * 60 * 60)
        let today = ProdToday(date: old, checkedAt: old, proposals: [], events: [], tasks: [])
        try cache.save(ProductivityCacheContent(savedAt: now, lastAnswered: now, today: today), serverId: "server-7")

        let loaded = try XCTUnwrap(cache.load(serverId: "server-7"))

        XCTAssertNil(loaded.today)
    }

    func testDeleteRemovesTheServersQueuedTasks() throws {
        let cache = makeCache(now: { self.now })
        let file = try cache.queueURL(serverId: "server-8")
        PendingTaskQueue(fileURL: file, now: { self.now }).enqueue(title: "Gone")

        cache.delete(serverId: "server-8")

        XCTAssertFalse(FileManager.default.fileExists(atPath: file.path))
    }

    func testCacheRoundTripsTheCopy() async throws {
        let cache = makeCache(now: { self.now })
        let service = FlakyProductivityService(now: now)
        let model = TasksModel(service: service, cache: cache, serverId: "server-2", now: { self.now })
        await model.load()

        let loaded = try XCTUnwrap(cache.load(serverId: "server-2"))
        let loadedTaskIds: [String] = loaded.tasks.map { $0.id }
        let modelTaskIds: [String] = model.tasks.map { $0.id }
        let loadedProposalIds: [String] = loaded.proposals.map { $0.id }
        let modelProposalIds: [String] = model.proposals.map { $0.id }
        XCTAssertEqual(loadedTaskIds, modelTaskIds)
        XCTAssertEqual(loadedProposalIds, modelProposalIds)
        let expectedStamp: Date = now
        XCTAssertEqual(loaded.lastAnswered, expectedStamp)
    }

    func testCopyOlderThanSevenDaysIsNotReturnedAndIsDeleted() throws {
        var clock = now!
        let cache = makeCache(now: { clock })
        try cache.save(ProductivityCacheContent(savedAt: clock, lastAnswered: clock, tasks: [ProdTask(id: "x", title: "X")]),
                       serverId: "server-3")
        XCTAssertNotNil(cache.load(serverId: "server-3"))

        clock = clock.addingTimeInterval(8 * 24 * 60 * 60)
        XCTAssertNil(cache.load(serverId: "server-3"))
        let url = try cache.fileURL(serverId: "server-3")
        XCTAssertFalse(FileManager.default.fileExists(atPath: url.path))
    }

    func testDeleteRemovesTheServersFile() throws {
        let cache = makeCache(now: { self.now })
        try cache.save(ProductivityCacheContent(savedAt: now, lastAnswered: now), serverId: "server-4")

        cache.delete(serverId: "server-4")

        XCTAssertNil(cache.load(serverId: "server-4"))
    }

    func testCacheFileIsExcludedFromBackup() throws {
        let cache = makeCache(now: { self.now })
        try cache.save(ProductivityCacheContent(savedAt: now, lastAnswered: now), serverId: "server-5")
        let url = try cache.fileURL(serverId: "server-5")

        let values = try url.resourceValues(forKeys: [.isExcludedFromBackupKey])
        XCTAssertEqual(values.isExcludedFromBackup, true)
    }

    func testCacheFileHasCompleteProtection() throws {
        #if targetEnvironment(simulator)
        // As StoreProtectionTests: the simulator does not report data protection. Runs on a device.
        throw XCTSkip("Data protection is not reported by the simulator")
        #endif
        let cache = makeCache(now: { self.now })
        try cache.save(ProductivityCacheContent(savedAt: now, lastAnswered: now), serverId: "server-6")
        let url = try cache.fileURL(serverId: "server-6")

        let attributes = try FileManager.default.attributesOfItem(atPath: url.path)
        XCTAssertEqual(attributes[.protectionKey] as? FileProtectionType, .complete)
    }

    func testServerIdIsCheckedBeforeItBecomesAFileName() {
        let cache = makeCache(now: { self.now })

        XCTAssertThrowsError(try cache.fileURL(serverId: "../escape"))
        XCTAssertThrowsError(try cache.fileURL(serverId: ""))
        XCTAssertNoThrow(try cache.fileURL(serverId: "7f3c-2a"))
    }
}

/// `SampleProductivityService` with switches for the connection and for refusals. Counts the calls that change data.
@MainActor
final class FlakyProductivityService: ProductivityService {
    let base: SampleProductivityService
    var offline = false
    var failAddAsOffline = false
    var refuseAdd = false
    /// Thrown by `today()` and `tasks()` when set, after the connection check.
    var todayError: Error?
    var tasksError: Error?
    /// Suspends the call, so two callers can overlap.
    var slowAdd = false
    var slowComplete = false
    /// Added to the sample's tasks, for cases the sample does not hold.
    var extraTasks: [ProdTask] = []
    private(set) var addCalls = 0
    private(set) var completeCalls = 0
    /// Thrown by the next `addTask` calls, in order, before the sample is used. Each call is recorded in `addClientIds`.
    var scriptedAddErrors: [Error] = []
    private(set) var addClientIds: [UUID] = []
    /// What `today()` says about the mapping and about adding. Nil keeps the sample's value.
    var configuredOverride: Bool?
    var canAddOverride: Bool?
    /// Thrown by `undoCompleteTask` when set, after the connection check.
    var undoError: Error?
    /// The gateway no longer lists a finished task.
    var dropsDoneTasks = false
    var listsNoTasks = false
    private(set) var undoCalls = 0

    init(now: Date) {
        base = SampleProductivityService(now: now)
    }

    private func check() throws {
        if offline { throw ProductivityError.offline }
    }

    func today() async throws -> ProdToday {
        try check()
        if let todayError { throw todayError }
        var answer = try await base.today()
        if let configuredOverride { answer.configured = configuredOverride }
        if let canAddOverride { answer.canAddTask = canAddOverride }
        return answer
    }
    func upcoming() async throws -> [ProdDay] { try check(); return try await base.upcoming() }
    func tasks() async throws -> [ProdTask] {
        try check()
        if let tasksError { throw tasksError }
        if listsNoTasks { return [] }
        return try await base.tasks() + extraTasks.filter { !dropsDoneTasks || $0.doneAt == nil }
    }
    func pendingProposals() async throws -> [ProdProposal] { try check(); return try await base.pendingProposals() }
    func proposal(id: String) async throws -> ProdProposal { try check(); return try await base.proposal(id: id) }
    func approve(id: String, argsHash: String) async throws -> ProdProposal.State {
        try check(); return try await base.approve(id: id, argsHash: argsHash)
    }
    func discard(id: String) async throws { try check(); try await base.discard(id: id) }
    func edit(id: String, argsHash: String, arguments: [ProdProposal.Argument]) async throws -> ProdProposal {
        try check(); return try await base.edit(id: id, argsHash: argsHash, arguments: arguments)
    }

    func addTask(title: String, clientId: UUID) async throws -> ProdTask {
        try check()
        addCalls += 1
        addClientIds.append(clientId)
        if !scriptedAddErrors.isEmpty { throw scriptedAddErrors.removeFirst() }
        if slowAdd { try await Task.sleep(nanoseconds: 20_000_000) }
        if failAddAsOffline { throw URLError(.networkConnectionLost) }
        if refuseAdd { throw ProductivityError.changed }
        return try await base.addTask(title: title, clientId: clientId)
    }

    func completeTask(id: String) async throws {
        try check()
        completeCalls += 1
        if slowComplete { try await Task.sleep(nanoseconds: 20_000_000) }
        // Tasks added for a test are not in the sample, so they are finished here.
        if let index = extraTasks.firstIndex(where: { $0.id == id }) {
            extraTasks[index].doneAt = Date()
            return
        }
        try await base.completeTask(id: id)
    }

    func undoCompleteTask(id: String) async throws {
        try check()
        undoCalls += 1
        if let undoError { throw undoError }
        if let index = extraTasks.firstIndex(where: { $0.id == id }) {
            extraTasks[index].doneAt = nil
        }
    }

    func toolsServers() async throws -> [ToolsServer] { try check(); return try await base.toolsServers() }
    func saveRules(serverId: String, tools: [ProdTool]) async throws {
        try check(); try await base.saveRules(serverId: serverId, tools: tools)
    }
    func setDefault(serverId: String, enabled: Bool) async throws -> Bool { enabled }
    func startSession(serverIds: [String], shell: Bool) async throws -> String {
        try check(); return try await base.startSession(serverIds: serverIds, shell: shell)
    }
    func routines() async throws -> [ProdRoutine] { try check(); return try await base.routines() }
    func routine(id: String) async throws -> ProdRoutine { try check(); return try await base.routine(id: id) }
    func saveRoutine(_ routine: ProdRoutine) async throws -> ProdRoutine {
        try check(); return try await base.saveRoutine(routine)
    }
    func setRoutineEnabled(id: String, enabled: Bool) async throws -> ProdRoutine {
        try check(); return try await base.setRoutineEnabled(id: id, enabled: enabled)
    }
    func deleteRoutine(id: String) async throws { try check(); try await base.deleteRoutine(id: id) }
    func templates() async throws -> [ProdTemplate] { try check(); return try await base.templates() }
    func draftRoutine(description: String) async throws -> ProdRoutine {
        try check(); return try await base.draftRoutine(description: description)
    }
    func rehearse(routineId: String) async throws -> ProdRehearsal {
        try check(); return try await base.rehearse(routineId: routineId)
    }
    func files(routineId: String) async throws -> ProdRoutineFiles {
        try check(); return try await base.files(routineId: routineId)
    }
    func saveFiles(routineId: String, currentVersion: Int, agent: String, skill: String) async throws -> ProdRoutineFiles {
        try check(); return try await base.saveFiles(routineId: routineId, currentVersion: currentVersion, agent: agent, skill: skill)
    }
}
