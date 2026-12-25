import XCTest
@testable import ACPCode

/// The offline copy of the productivity screens (PLAN 13.8, D-148): a copy is kept, aged out after seven days,
/// partly dropped by the age of each part, and removed with its server. Uses a temporary folder and a fixed clock.
final class ProductivityCacheTests: XCTestCase {
    private var directory: URL!
    private var clock: Date!

    override func setUpWithError() throws {
        directory = FileManager.default.temporaryDirectory.appendingPathComponent("prod-cache-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        clock = Date(timeIntervalSince1970: 1_800_000_000)
    }

    override func tearDownWithError() throws {
        try? FileManager.default.removeItem(at: directory)
    }

    private func cache() -> ProductivityCache {
        ProductivityCache(directory: directory, now: { [unowned self] in self.clock })
    }

    private let server = UUID().uuidString

    func testASavedCopyLoadsBackWithItsAnswerTime() throws {
        let saved = ProductivityCacheContent(savedAt: clock, lastAnswered: clock,
                                             tasks: [ProdTask(id: "t1", title: "Send the invoice")])
        try cache().save(saved, serverId: server)
        let loaded = try XCTUnwrap(cache().load(serverId: server))
        XCTAssertEqual(loaded.lastAnswered, clock)
        XCTAssertEqual(loaded.tasks.map(\.title), ["Send the invoice"])
    }

    func testACopyOlderThanSevenDaysIsDroppedAndItsFileRemoved() throws {
        let c = cache()
        try c.save(ProductivityCacheContent(savedAt: clock, lastAnswered: clock), serverId: server)
        clock = clock.addingTimeInterval(ProductivityCache.maxAge + 1)
        XCTAssertNil(cache().load(serverId: server))
        let url = try c.fileURL(serverId: server)
        XCTAssertFalse(FileManager.default.fileExists(atPath: url.path))
    }

    func testAnOldTasksPartIsDroppedWhileTheUpcomingTimeStays() throws {
        let old = clock.addingTimeInterval(-ProductivityCache.maxAge - 10)
        let content = ProductivityCacheContent(
            savedAt: clock, lastAnswered: clock,
            tasks: [ProdTask(id: "t1", title: "Old task")],
            proposals: []
        )
        var withTimes = content
        withTimes.tasksAt = old
        withTimes.upcomingAt = clock
        try cache().save(withTimes, serverId: server)
        let loaded = try XCTUnwrap(cache().load(serverId: server))
        XCTAssertTrue(loaded.tasks.isEmpty, "a tasks part older than the limit is dropped")
        XCTAssertNil(loaded.tasksAt)
        XCTAssertEqual(loaded.upcomingAt, clock, "a recent upcoming part is kept")
    }

    func testAnOldUpcomingPartLeavesTheRecentTasksPart() throws {
        var content = ProductivityCacheContent(savedAt: clock, lastAnswered: clock,
                                               tasks: [ProdTask(id: "t1", title: "Keep me")])
        content.upcomingAt = clock.addingTimeInterval(-ProductivityCache.maxAge - 10)
        content.tasksAt = clock
        try cache().save(content, serverId: server)
        let loaded = try XCTUnwrap(cache().load(serverId: server))
        XCTAssertNil(loaded.upcomingAt)
        XCTAssertEqual(loaded.tasks.map(\.title), ["Keep me"])
    }

    func testUpdateCreatesACopyWhenNoneExists() throws {
        try cache().update(serverId: server) { $0.tasks = [ProdTask(id: "t1", title: "First")] }
        let loaded = try XCTUnwrap(cache().load(serverId: server))
        XCTAssertEqual(loaded.tasks.map(\.title), ["First"])
    }

    func testUpdateChangesAnExistingCopyAndKeepsTheRest() throws {
        try cache().save(ProductivityCacheContent(savedAt: clock, lastAnswered: clock,
                                                  tasks: [ProdTask(id: "t1", title: "A")]), serverId: server)
        try cache().update(serverId: server) { $0.tasks.append(ProdTask(id: "t2", title: "B")) }
        let loaded = try XCTUnwrap(cache().load(serverId: server))
        XCTAssertEqual(loaded.tasks.map(\.title), ["A", "B"])
        XCTAssertEqual(loaded.lastAnswered, clock)
    }

    func testDeleteRemovesTheCopyOfOneServer() throws {
        let other = UUID().uuidString
        try cache().save(ProductivityCacheContent(savedAt: clock, lastAnswered: clock), serverId: server)
        try cache().save(ProductivityCacheContent(savedAt: clock, lastAnswered: clock), serverId: other)
        cache().delete(serverId: server)
        XCTAssertNil(cache().load(serverId: server))
        XCTAssertNotNil(cache().load(serverId: other), "another server's copy is not touched")
    }

    func testRemoveCopyLeavesLaterSavesWorking() throws {
        try cache().save(ProductivityCacheContent(savedAt: clock, lastAnswered: clock), serverId: server)
        cache().removeCopy(serverId: server)
        XCTAssertNil(cache().load(serverId: server))
        try cache().save(ProductivityCacheContent(savedAt: clock, lastAnswered: clock,
                                                  tasks: [ProdTask(id: "t9", title: "After")]), serverId: server)
        XCTAssertEqual(cache().load(serverId: server)?.tasks.map(\.title), ["After"])
    }

    func testAnUnreadableFileIsRemovedAndReadsAsNothing() throws {
        let url = try cache().fileURL(serverId: server)
        try Data("not json".utf8).write(to: url)
        XCTAssertNil(cache().load(serverId: server))
        XCTAssertFalse(FileManager.default.fileExists(atPath: url.path))
    }
}
