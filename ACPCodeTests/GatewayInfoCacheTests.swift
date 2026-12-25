import XCTest
import ACPClient
@testable import ACPCode

/// The gateway's identity kept on the phone, so the Productivity tab shows offline (FR-65, PLAN 13.8).
@MainActor
final class GatewayInfoCacheTests: XCTestCase {
    private var directory: URL!
    private var clock: Date!

    override func setUp() async throws {
        try await super.setUp()
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("gateway-info-\(UUID().uuidString)", isDirectory: true)
        clock = Calendar.current.date(bySettingHour: 10, minute: 0, second: 0, of: Date())!
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
        try await super.tearDown()
    }

    private func makeCache() -> GatewayInfoCache {
        GatewayInfoCache(directory: directory, now: { self.clock })
    }

    private let withWorkspace = GatewayInfo(
        version: "0.3.0",
        extensions: ["projects", "sessions", "approvals", "productivity"],
        runners: [GatewayRunner(id: "bob", name: "Bob"), GatewayRunner(id: "omp", name: "oh-my-pi")],
        defaultRunner: "bob"
    )

    private let withoutWorkspace = GatewayInfo(
        version: "0.3.0", extensions: ["projects", "sessions"], runners: [], defaultRunner: nil
    )

    // MARK: - Save and load

    func testASavedGatewayInfoLoadsWithItsExtensionsAndRunners() throws {
        let cache = makeCache()
        try cache.save(withWorkspace, serverId: "gw-1")

        let loaded = try XCTUnwrap(cache.load(serverId: "gw-1"))
        XCTAssertEqual(loaded, withWorkspace)
        XCTAssertTrue(loaded.supports("productivity"))
        XCTAssertTrue(loaded.supports("sessions"))
    }

    func testAServerWithNoCopyLoadsNil() {
        XCTAssertNil(makeCache().load(serverId: "never-seen"))
    }

    func testAnInvalidServerIdIsRefusedAndNothingIsWritten() {
        let cache = makeCache()
        XCTAssertThrowsError(try cache.save(withWorkspace, serverId: "../escape"))
        XCTAssertNil(cache.load(serverId: "../escape"))
    }

    func testTheStoredRecordHoldsNoSecret() throws {
        let cache = makeCache()
        try cache.save(withWorkspace, serverId: "gw-secret")
        let text = try String(contentsOf: XCTUnwrap(try? cache.fileURL(serverId: "gw-secret")), encoding: .utf8)

        for word in ["token", "secret", "Bearer", "password"] {
            XCTAssertFalse(text.localizedCaseInsensitiveContains(word), "stored record must not hold \(word)")
        }
    }

    // MARK: - Ageing and damaged files

    func testACopyOlderThanTheMaximumAgeIsNotReturnedAndIsDeleted() throws {
        let cache = makeCache()
        try cache.save(withWorkspace, serverId: "gw-old")
        clock = clock.addingTimeInterval(ProductivityCache.maxAge + 1)

        XCTAssertNil(cache.load(serverId: "gw-old"))
        XCTAssertFalse(FileManager.default.fileExists(atPath: try cache.fileURL(serverId: "gw-old").path))
    }

    func testACopyYoungerThanTheMaximumAgeIsStillReturned() throws {
        let cache = makeCache()
        try cache.save(withWorkspace, serverId: "gw-young")
        clock = clock.addingTimeInterval(ProductivityCache.maxAge - 60)

        XCTAssertEqual(cache.load(serverId: "gw-young"), withWorkspace)
    }

    func testAnUndecodableFileLoadsNilAndIsDeleted() throws {
        let cache = makeCache()
        let url = try cache.fileURL(serverId: "gw-bad")
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        try Data("not json".utf8).write(to: url)

        XCTAssertNil(cache.load(serverId: "gw-bad"))
        XCTAssertFalse(FileManager.default.fileExists(atPath: url.path))
    }

    // MARK: - The live answer replaces the copy

    func testALaterAnswerWithoutTheWorkspaceRemovesTheProductivityExtension() throws {
        let cache = makeCache()
        try cache.save(withWorkspace, serverId: "gw-lost")
        try cache.save(withoutWorkspace, serverId: "gw-lost")

        let loaded = try XCTUnwrap(cache.load(serverId: "gw-lost"))
        XCTAssertFalse(loaded.supports("productivity"))
        XCTAssertTrue(loaded.supports("sessions"))
    }

    // MARK: - Removal with the server

    func testDeleteRemovesTheCopyAndLaterSavesAreRefused() throws {
        let cache = makeCache()
        try cache.save(withWorkspace, serverId: "gw-gone")
        cache.delete(serverId: "gw-gone")

        XCTAssertNil(cache.load(serverId: "gw-gone"))
        XCTAssertThrowsError(try cache.save(withWorkspace, serverId: "gw-gone")) { error in
            XCTAssertEqual(error as? ProductivityCacheError, .serverRemoved)
        }
    }

    func testForgetServerRemovesTheGatewayFileOfThatServerOnly() throws {
        let cache = makeCache()
        let removed = UUID()
        let kept = UUID()
        try cache.save(withWorkspace, serverId: removed.uuidString)
        try cache.save(withWorkspace, serverId: kept.uuidString)

        GatewayInfoCache.forgetServer(removed, directory: directory)

        XCTAssertNil(cache.load(serverId: removed.uuidString))
        XCTAssertEqual(cache.load(serverId: kept.uuidString), withWorkspace)
    }

    // MARK: - Restore at launch

    func testRestoreReturnsOnlyTheServersThatHaveACopy() throws {
        let cache = makeCache()
        let gateway = UUID()
        let plain = UUID()
        try cache.save(withWorkspace, serverId: gateway.uuidString)

        let restored = GatewayInfoCache.restore(serverIds: [gateway, plain], cache: cache)

        XCTAssertEqual(restored, [gateway: withWorkspace])
        XCTAssertNil(restored[plain])
    }
}

@MainActor
final class GatewayInfoCacheRemoveTests: XCTestCase {
    func testAServerThatStopsBeingAGatewayLosesItsCopyAndCanBeSavedAgain() throws {
        let directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("gateway-info-remove-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: directory) }
        let cache = GatewayInfoCache(directory: directory)
        let info = GatewayInfo(version: "0.3.0", extensions: ["sessions", "productivity"])

        try cache.save(info, serverId: "gw-flip")
        cache.remove(serverId: "gw-flip")
        XCTAssertNil(cache.load(serverId: "gw-flip"))

        try cache.save(info, serverId: "gw-flip")
        XCTAssertEqual(cache.load(serverId: "gw-flip"), info)
    }
}
