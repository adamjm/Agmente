import XCTest
import ACPClient
@testable import ACPCode

/// Offline behaviour of Today and Tasks (docs/design/productivity-area-plan.md 6.4, FR-65, T-77).
@MainActor
final class ProductivityOfflineTests: XCTestCase {
    private var directory: URL!
    private var clock: Date!

    override func setUp() async throws {
        try await super.setUp()
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("prod-offline-\(UUID().uuidString)", isDirectory: true)
        clock = Calendar.current.date(bySettingHour: 10, minute: 0, second: 0, of: Date())!
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
        try await super.tearDown()
    }

    private var now: Date { clock }

    private func makeCache() -> ProductivityCache {
        ProductivityCache(directory: directory, now: { self.clock })
    }

    private func makeService() -> FlakyProductivityService {
        FlakyProductivityService(now: clock)
    }

    private func makeToday(_ cache: ProductivityCache, service: FlakyProductivityService, serverId: String,
                           queue: PendingTaskQueue? = nil) -> TodayModel {
        TodayModel(service: service, now: { self.clock }, cache: cache, serverId: serverId, queue: queue)
    }

    // MARK: - Live loads keep the copy

    func testALiveTodayLoadSavesTheCopy() async throws {
        let cache = makeCache()
        let model = makeToday(cache, service: makeService(), serverId: "offline-1")

        await model.load()

        XCTAssertFalse(model.isOffline)
        let saved = try XCTUnwrap(cache.load(serverId: "offline-1"))
        XCTAssertNotNil(saved.today)
        XCTAssertEqual(saved.lastAnswered, now)
    }

    // MARK: - Offline: the copy with its age, and no approval

    func testOfflineTodayShowsTheCopyWithItsAgeAndOffersNoApproval() async throws {
        let cache = makeCache()
        let online = makeToday(cache, service: makeService(), serverId: "offline-2")
        await online.load()
        let answeredAt = now
        clock = clock.addingTimeInterval(3_600)

        let service = makeService()
        service.offline = true
        let model = makeToday(cache, service: service, serverId: "offline-2")
        await model.load()

        XCTAssertTrue(model.isOffline)
        XCTAssertNotNil(model.today)
        XCTAssertEqual(model.lastAnswered, answeredAt)
        XCTAssertFalse(model.canApprove)
    }

    func testOfflineWithNoCopyShowsNothingSaved() async {
        let service = makeService()
        service.offline = true
        let model = makeToday(makeCache(), service: service, serverId: "offline-3")

        await model.load()

        XCTAssertTrue(model.isOffline)
        XCTAssertNil(model.today)
        XCTAssertNil(model.lastAnswered)
    }

    // MARK: - Only an unreachable gateway is offline

    func testARefusalIsNotShownAsOffline() async {
        let service = makeService()
        service.todayError = ProductivityError.refused("The calendar server is off.")
        let model = makeToday(makeCache(), service: service, serverId: "offline-4")

        await model.load()

        XCTAssertFalse(model.isOffline)
        XCTAssertEqual(model.errorMessage, "The calendar server is off.")
    }

    func testAServiceThatCannotBeReachedFromTheMacIsNotOffline() async {
        let service = makeService()
        service.todayError = ProductivityError.serverUnreachable
        let model = makeToday(makeCache(), service: service, serverId: "offline-5")

        await model.load()

        XCTAssertFalse(model.isOffline)
        XCTAssertEqual(model.errorMessage, ProductivityError.serverUnreachable.message)
    }

    // MARK: - Queued tasks: sent once on reconnect, with the same id

    func testATaskQueuedOfflineIsSentOnceOnReconnectWithTheSameId() async throws {
        let queue = PendingTaskQueue(now: { self.clock })
        let queued = try XCTUnwrap(queue.enqueue(title: "Call Priya"))
        let service = makeService()
        service.offline = true
        let model = makeToday(makeCache(), service: service, serverId: "offline-6", queue: queue)

        await model.load()
        XCTAssertEqual(queue.items.count, 1)

        service.offline = false
        await model.load()
        XCTAssertTrue(queue.items.isEmpty)
        XCTAssertEqual(service.addClientIds, [queued.id])

        await model.load()
        XCTAssertEqual(service.addCalls, 1)
    }

    // MARK: - Tasks

    func testTasksShowTheCopyWhenOffline() async throws {
        let cache = makeCache()
        let online = TasksModel(service: makeService(), cache: cache, serverId: "offline-7", now: { self.clock })
        await online.load()
        let count = online.tasks.count
        XCTAssertGreaterThan(count, 0)

        let service = makeService()
        service.offline = true
        let model = TasksModel(service: service, cache: cache, serverId: "offline-7", now: { self.clock })
        await model.load()

        XCTAssertTrue(model.isOffline)
        XCTAssertEqual(model.tasks.count, count)
    }

    func testATasksRefusalIsNotShownAsOffline() async {
        let service = makeService()
        service.tasksError = ProductivityError.refused("Tasks are off.")
        let model = TasksModel(service: service, cache: makeCache(), serverId: "offline-8", now: { self.clock })

        await model.load()

        XCTAssertFalse(model.isOffline)
        XCTAssertEqual(model.state, .failed("Tasks are off."))
    }

    // MARK: - One queue per server file

    func testScreensOfOneServerShareOneQueue() {
        let url = directory.appendingPathComponent("shared.queue.json")
        let first = PendingTaskQueues.shared(for: url, now: { self.clock })
        let second = PendingTaskQueues.shared(for: url, now: { self.clock })

        XCTAssertTrue(first === second)
        first.enqueue(title: "One")
        second.enqueue(title: "Two")
        XCTAssertEqual(PendingTaskQueue(fileURL: url).items.map { $0.title }, ["One", "Two"])
    }

    // MARK: - Upcoming (design 6.2: states as Today)

    func testOfflineUpcomingShowsTheCopyAndOffersNothingToDo() async throws {
        let cache = makeCache()
        let online = UpcomingModel(service: makeService(), now: { self.clock }, cache: cache, serverId: "up-1")
        await online.load()
        let days = online.days
        XCTAssertGreaterThan(days.count, 0)
        let readAt = now
        clock = clock.addingTimeInterval(600)

        let service = makeService()
        service.offline = true
        let model = UpcomingModel(service: service, now: { self.clock }, cache: cache, serverId: "up-1")
        await model.load()

        XCTAssertEqual(model.phase, .loaded)
        XCTAssertTrue(model.isOffline)
        XCTAssertEqual(model.days.map { $0.date }, days.map { $0.date })
        XCTAssertEqual(model.lastAnswered, readAt)
        var tentative = ProdEvent(id: "t", title: "T", start: now, end: now, detail: "")
        tentative.isTentative = true
        tentative.proposalId = "p1"
        XCTAssertNil(model.proposalId(for: tentative))
        await model.complete(ProdTask(id: "a/b", title: "Due"))
        XCTAssertEqual(service.completeCalls, 0)
    }

    // MARK: - Age of each part

    func testALaterSaveByAnotherScreenDoesNotRenewAnOldTasksOrUpcomingCopy() async throws {
        let cache = makeCache()
        await TasksModel(service: makeService(), cache: cache, serverId: "age-1", now: { self.clock }).load()
        await UpcomingModel(service: makeService(), now: { self.clock }, cache: cache, serverId: "age-1").load()
        clock = clock.addingTimeInterval(6 * 86_400)
        try cache.update(serverId: "age-1") { $0.lastAnswered = self.clock }
        clock = clock.addingTimeInterval(2 * 86_400)

        let loaded = try XCTUnwrap(cache.load(serverId: "age-1"))

        XCTAssertTrue(loaded.tasks.isEmpty)
        XCTAssertTrue(loaded.proposals.isEmpty)
        XCTAssertTrue(loaded.upcoming.isEmpty)
    }

    func testACopyFromAnotherDayNamesTheDay() {
        let old = now.addingTimeInterval(-3 * 86_400)
        XCTAssertTrue(OfflineBanner.moment(old, now: now).contains(ProdFormat.day(old)))
        XCTAssertFalse(OfflineBanner.moment(now, now: now).contains(ProdFormat.day(now)))
    }

    // MARK: - Removed server

    func testNothingWritesTheFilesOfARemovedServerBack() async throws {
        let cache = makeCache()
        let url = try cache.queueURL(serverId: "gone-1")
        let queue = PendingTaskQueues.shared(for: url, now: { self.clock })
        queue.enqueue(title: "Secret errand")

        cache.delete(serverId: "gone-1")
        queue.enqueue(title: "Late write")
        XCTAssertThrowsError(try cache.update(serverId: "gone-1") { $0.lastAnswered = self.clock })

        XCTAssertFalse(FileManager.default.fileExists(atPath: url.path))
        XCTAssertFalse(FileManager.default.fileExists(atPath: try cache.fileURL(serverId: "gone-1").path))
    }

    // MARK: - No live connection

    func testWithoutAConnectionEveryAnswerIsOffline() async {
        let service = OfflineProductivityService(scope: "off-1")
        await makeToday(makeCache(), service: makeService(), serverId: "off-1").load()

        let offline = TodayModel(service: service, now: { self.clock }, cache: makeCache(), serverId: "off-1")
        await offline.load()

        XCTAssertTrue(offline.isOffline)
        XCTAssertNotNil(offline.today)
        do {
            _ = try await service.approve(id: "p1", argsHash: "h")
            XCTFail("approved without a connection")
        } catch {
            XCTAssertEqual(error as? ProductivityError, .offline)
        }
    }

    func testTheScreenIsMadeAgainWhenTheConnectionChanges() {
        let server = UUID()
        let first = NSObject(), second = NSObject()
        let keys = [AppViewModel.agendaKey(serverId: server, connection: nil),
                    AppViewModel.agendaKey(serverId: server, connection: first),
                    AppViewModel.agendaKey(serverId: server, connection: second),
                    AppViewModel.agendaKey(serverId: UUID(), connection: nil)]
        XCTAssertEqual(Set(keys).count, 4)
    }

    func testAnOfflineInboxOffersNoHeldApproval() {
        let projects = [GatewayProject(id: "work", name: "Productivity", path: "/p/work", kind: "productivity")]
        let held = [GatewayApproval(approvalId: "a", sessionId: "s", projectId: "work", toolCall: .object([:]),
                                    options: [], since: "")]

        XCTAssertEqual(ApprovalsInboxView.workspaceApprovals(held, projects: projects).count, 1)
        XCTAssertTrue(ApprovalsInboxView.workspaceApprovals(held, projects: projects, offline: true).isEmpty)
    }

    // MARK: - A sent task is read back

    func testTodayReadsAgainAfterSendingAQueuedTask() async {
        let queue = PendingTaskQueue(now: { self.clock })
        queue.enqueue(title: "Call Priya")
        let model = makeToday(makeCache(), service: makeService(), serverId: "back-1", queue: queue)

        await model.load()

        XCTAssertTrue(model.today?.tasks.contains { $0.title == "Call Priya" } == true)
    }
}
