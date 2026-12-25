import XCTest
import ACP
import ACPClient
@testable import ACPCode

/// The phone's copy of a gateway's identity decides what is shown, never what is sent (FR-65, PLAN 13.8).
@MainActor
final class GatewayInfoLiveTests: XCTestCase {
    private var directory: URL!
    private var storage: SessionStorage!
    private var defaults: UserDefaults!
    private var cache: GatewayInfoCache!

    private let withWorkspace = GatewayInfo(
        version: "0.3.0", extensions: ["projects", "sessions", "approvals", "git", "push", "productivity"])
    private let withoutWorkspace = GatewayInfo(version: "0.3.0", extensions: ["projects", "sessions"])

    override func setUp() async throws {
        try await super.setUp()
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("gateway-live-\(UUID().uuidString)", isDirectory: true)
        storage = .inMemory()
        defaults = UserDefaults(suiteName: "GatewayInfoLiveTests.\(UUID().uuidString)")!
        cache = GatewayInfoCache(directory: directory)
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
        try await super.tearDown()
    }

    private func makeModel() -> AppViewModel {
        AppViewModel(storage: storage, defaults: defaults, shouldStartNetworkMonitoring: false,
                     shouldConnectOnStartup: false, gatewayInfoCache: cache)
    }

    /// A cold launch: one saved server, a copy of its gateway identity, and no `initialize` in this run. The
    /// service exists, as it does while a connection is being made.
    private func coldLaunch(copy: GatewayInfo) throws -> (AppViewModel, UUID) {
        let first = makeModel()
        first.addServer(name: "Mac", scheme: "ws", host: "localhost:9", token: "", cfAccessClientId: "",
                        cfAccessClientSecret: "", workingDirectory: "/tmp")
        let id = try XCTUnwrap(first.selectedServerId)
        try cache.save(copy, serverId: id.uuidString)

        let model = makeModel()
        let client = ACPClient(configuration: .init(endpoint: URL(string: "ws://localhost:9")!, pingInterval: nil))
        model.setServiceForTesting(ACPService(client: client))
        return (model, id)
    }

    /// The server's own `initialize` answer, parsed and applied as the app does it.
    private func answerInitialize(_ model: AppViewModel, with info: GatewayInfo?) throws {
        var result: [String: ACP.Value] = ["protocolVersion": .int(1)]
        if let info {
            result["_meta"] = .object(["acpcode/gateway": .object([
                "version": .string(info.version),
                "extensions": .array(info.extensions.map { .string($0) }),
            ])])
        }
        let parsed = try XCTUnwrap(ACPInitializeParser.parse(result: .object(result)))
        XCTAssertEqual(parsed.gateway, info)
        model.applyInitializeResult(parsed, serverId: try XCTUnwrap(model.selectedServerId))
    }

    /// The builder follows the server on screen: an answer of another server neither offers nor hides it.
    func testTheBuilderFollowsTheSelectedServer() throws {
        let model = makeModel()
        func add(_ host: String) throws -> UUID {
            model.addServer(name: host, scheme: "ws", host: host, token: "", cfAccessClientId: "",
                            cfAccessClientSecret: "", workingDirectory: "/tmp")
            return try XCTUnwrap(model.servers.last?.id)
        }
        let first = try add("localhost:9"), second = try add("localhost:10")
        model.selectServer(first)
        try answerInitialize(model, with: GatewayInfo(version: "1", extensions: ["projects", "sessions", "builder"]))
        XCTAssertTrue(BuilderAvailability.shared.offered)

        let other = try XCTUnwrap(ACPInitializeParser.parse(result: .object(["protocolVersion": .int(1)])))
        model.applyInitializeResult(other, serverId: second)
        XCTAssertTrue(BuilderAvailability.shared.offered, "a late answer of the other server changes nothing")

        model.selectServer(second)
        XCTAssertFalse(BuilderAvailability.shared.offered, "the other server has no builder")
        model.selectServer(first)
        XCTAssertTrue(BuilderAvailability.shared.offered)
    }

    func testTheCopyShowsTheTabsButNothingIsAskedOfTheServer() throws {
        let (model, _) = try coldLaunch(copy: withWorkspace)

        XCTAssertTrue(model.selectedServerIsGatewayHome)
        XCTAssertTrue(model.selectedGatewayHasProductivity)
        XCTAssertFalse(model.selectedGatewayIsLive)
        XCTAssertNil(model.selectedGatewayClient(), "no _acpcode call before initialize")
        XCTAssertNil(model.productivityService())
        XCTAssertFalse(try XCTUnwrap(model.selectedServerViewModel).isGatewayServer)
    }

    func testAfterInitializeTheGatewayIsUsed() throws {
        let (model, _) = try coldLaunch(copy: withWorkspace)

        try answerInitialize(model, with: withWorkspace)

        XCTAssertTrue(model.selectedGatewayIsLive)
        XCTAssertNotNil(model.selectedGatewayClient())
        XCTAssertNotNil(model.productivityService())
    }

    func testTheServersAnswerReplacesTheCopy() throws {
        let (model, id) = try coldLaunch(copy: withoutWorkspace)

        try answerInitialize(model, with: withWorkspace)
        XCTAssertEqual(cache.load(serverId: id.uuidString), withWorkspace)

        try answerInitialize(model, with: nil) // no longer a gateway
        XCTAssertNil(cache.load(serverId: id.uuidString))
        XCTAssertFalse(model.selectedServerIsGatewayHome)
    }

    func testTheAgendaIsTheOfflineCopyUntilInitialize() throws {
        let (model, id) = try coldLaunch(copy: withWorkspace)

        let screens = try XCTUnwrap(model.agendaScreens())

        XCTAssertEqual(screens.key, AppViewModel.agendaKey(serverId: id, connection: nil))
        XCTAssertTrue(screens.service is OfflineProductivityService)
    }

    func testAProductivityLinkStillWaitsForTheServersOwnAnswer() throws {
        for copy in [withWorkspace, withoutWorkspace] {
            let (model, _) = try coldLaunch(copy: copy)
            XCTAssertEqual(model.resolveDeepLink(DeepLink.productivity(.approvals).url), .productivityPending(.approvals))

            try answerInitialize(model, with: withWorkspace)
            XCTAssertEqual(model.selectedProductivityReadiness, .available)
        }
    }

    func testThePhonesSessionsAreListedUntilTheGatewayAnswers() throws {
        let (model, id) = try coldLaunch(copy: withWorkspace)
        storage.saveSession(StoredSessionInfo(sessionId: "s1", title: "Kept", cwd: "/tmp", updatedAt: Date()), forServerId: id)

        XCTAssertEqual(model.allSessionsInputs().first { $0.serverId == id }?.sessions.map(\.id), ["s1"])

        try answerInitialize(model, with: withWorkspace)
        XCTAssertEqual(model.allSessionsInputs().first { $0.serverId == id }?.sessions.map(\.id), [],
                       "the gateway home lists them then")
    }

    func testNoPushRegistrationIsTouchedBeforeInitialize() async throws {
        let (model, id) = try coldLaunch(copy: withWorkspace)
        RemotePushRegistry.record(.sent, serverId: id)
        defer { RemotePushRegistry.record(.skippedNoPush, serverId: id) }

        await model.syncPushTokenToAllGateways()

        XCTAssertTrue(RemotePushRegistry.isRegistered(serverId: id))
    }

    private func edit(_ model: AppViewModel, _ id: UUID, name: String, host: String) throws {
        model.updateServer(id, with: ValidatedServerConfiguration(
            name: name, scheme: "ws", host: host, token: "", cfAccessClientId: "", cfAccessClientSecret: "",
            workingDirectory: "/tmp", serverType: .acp, agentInfo: nil))
    }

    private func saveAgendaCopy(_ id: UUID) throws {
        try ProductivityCache(directory: directory)
            .save(ProductivityCacheContent(savedAt: Date(), lastAnswered: Date()), serverId: id.uuidString)
    }

    func testAServerMovedToAnotherHostLosesTheCopyAndIsNotLive() throws {
        let (model, id) = try coldLaunch(copy: withWorkspace)
        try answerInitialize(model, with: withWorkspace)
        try saveAgendaCopy(id)

        try edit(model, id, name: "Mac", host: "localhost:10")

        XCTAssertNil(model.gatewayInfos[id])
        XCTAssertNil(cache.load(serverId: id.uuidString))
        XCTAssertNil(ProductivityCache(directory: directory).load(serverId: id.uuidString))
        XCTAssertFalse(model.selectedServerIsGatewayHome)
        XCTAssertFalse(model.selectedGatewayIsLive)
        XCTAssertNil(try XCTUnwrap(model.selectedServerViewModel).gatewayInfo)
        XCTAssertNoThrow(try saveAgendaCopy(id), "the server is still there, so it can be saved to again")
    }

    func testARenameKeepsTheCopy() throws {
        let (model, id) = try coldLaunch(copy: withWorkspace)
        try saveAgendaCopy(id)

        try edit(model, id, name: "Studio", host: "localhost:9")

        XCTAssertEqual(model.gatewayInfos[id], withWorkspace)
        XCTAssertEqual(cache.load(serverId: id.uuidString), withWorkspace)
        XCTAssertNotNil(ProductivityCache(directory: directory).load(serverId: id.uuidString))
    }
}
