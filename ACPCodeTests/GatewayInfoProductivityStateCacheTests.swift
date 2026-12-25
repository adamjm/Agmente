import XCTest
import ACPClient
@testable import ACPCode

/// The Productivity state survives in the saved gateway copy, and an old copy still loads (28.3).
@MainActor
final class GatewayInfoProductivityStateCacheTests: XCTestCase {
    private var directory: URL!

    override func setUp() async throws {
        try await super.setUp()
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("gateway-info-state-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
        try await super.tearDown()
    }

    /// A record as the app wrote it before `productivityState` existed. Dates use Codable's default (seconds).
    private func oldRecord(version: String, extensions: String) -> String {
        #"{"savedAt":\#(Date().timeIntervalSinceReferenceDate),"version":"\#(version)","extensions":\#(extensions),"runners":[],"defaultRunner":null}"#
    }

    func testTheOffStateSurvivesASaveAndLoad() throws {
        let cache = GatewayInfoCache(directory: directory)
        try cache.save(GatewayInfo(version: "0.4.0", extensions: ["projects"], productivityState: .off), serverId: "gw-off")
        let loaded = try XCTUnwrap(cache.load(serverId: "gw-off"))
        XCTAssertEqual(loaded.productivityState, .off)
    }

    func testTheOnStateSurvivesASaveAndLoad() throws {
        let cache = GatewayInfoCache(directory: directory)
        try cache.save(GatewayInfo(version: "0.4.0", extensions: ["projects"], productivityState: .on), serverId: "gw-on")
        XCTAssertEqual(try XCTUnwrap(cache.load(serverId: "gw-on")).productivityState, .on)
    }

    func testAnOldCopyWithNoStateStillLoadsAndTakesTheExtensionsAsBefore() throws {
        let cache = GatewayInfoCache(directory: directory)
        // A copy written before the field existed: no productivityState key at all.
        let oldJSON = oldRecord(version: "0.3.0", extensions: #"["projects","productivity"]"#)
        let url = try cache.fileURL(serverId: "gw-old")
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        try Data(oldJSON.utf8).write(to: url)

        let loaded = try XCTUnwrap(cache.load(serverId: "gw-old"))
        XCTAssertEqual(loaded.productivityState, .on, "the extension decides for an old copy")
        XCTAssertEqual(loaded.version, "0.3.0")
    }

    func testAnOldCopyWithNoExtensionIsUnknown() throws {
        let cache = GatewayInfoCache(directory: directory)
        let oldJSON = oldRecord(version: "0.2.0", extensions: #"["projects"]"#)
        let url = try cache.fileURL(serverId: "gw-plain")
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        try Data(oldJSON.utf8).write(to: url)
        XCTAssertEqual(try XCTUnwrap(cache.load(serverId: "gw-plain")).productivityState, .unknown)
    }
}
