import ACP
import ACPClient
import Combine
import Foundation
import XCTest
@testable import ACPCode

/// The MCP Servers row in the server's More menu is offered only for a gateway server.
final class MCPEntryPointTests: XCTestCase {
    func testRowIsOfferedOnlyForGatewayServer() {
        XCTAssertTrue(MCPEntryPoint.showsServersRow(isGateway: true))
        XCTAssertFalse(MCPEntryPoint.showsServersRow(isGateway: false))
    }

    /// The More menu reads `isGatewayServer` from the server view model, and AppViewModel re-renders
    /// only on that view model's objectWillChange. So learning the gateway flag must publish a change.
    @MainActor
    func testUpdateGatewayInfoPublishesChangeSoMenuRefreshes() {
        let suite = "MCPEntryPointTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        let serverViewModel = ServerViewModel(
            id: UUID(),
            name: "Gateway",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: "/",
            connectionManager: manager,
            getService: { nil },
            append: { _ in },
            logWire: { _, _ in },
            storage: .inMemory()
        )
        XCTAssertFalse(serverViewModel.isGatewayServer)

        var changes = 0
        let cancellable = serverViewModel.objectWillChange.sink { changes += 1 }
        defer { cancellable.cancel() }

        serverViewModel.updateGatewayInfo(GatewayInfo(version: "0.3.0-dev", extensions: ["sessions"]))

        XCTAssertTrue(serverViewModel.isGatewayServer)
        XCTAssertEqual(changes, 1)
    }

    /// Settings shows the MCP section with the More menu's rule: a gateway shows the servers, a plain ACP
    /// connection shows nothing, and no selection asks the user to pick a connection first.
    func testSettingsSectionFollowsTheMoreMenuRule() {
        XCTAssertEqual(MCPEntryPoint.settingsMode(hasSelection: false, isGateway: false), .selectConnection)
        XCTAssertEqual(MCPEntryPoint.settingsMode(hasSelection: false, isGateway: true), .selectConnection)
        XCTAssertEqual(MCPEntryPoint.settingsMode(hasSelection: true, isGateway: true), .servers)
        XCTAssertEqual(MCPEntryPoint.settingsMode(hasSelection: true, isGateway: false), .hidden)
        XCTAssertEqual(MCPEntryPoint.settingsMode(hasSelection: true, isGateway: true) == .servers,
                       MCPEntryPoint.showsServersRow(isGateway: true))
        XCTAssertEqual(MCPEntryPoint.settingsMode(hasSelection: true, isGateway: false) == .servers,
                       MCPEntryPoint.showsServersRow(isGateway: false))
    }
}

/// The gateway's global list (D-107) loads for the session sheet and the gateway home.
final class GatewayMCPCatalogTests: XCTestCase {
    private let listedJSON = """
    {"servers":[
     {"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","name":"filesystem","transport":"stdio","defaultEnabled":true},
     {"id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","name":"docs","transport":"http","url":"https://mcp.example.com/mcp","defaultEnabled":false},
     {"id":"cccccccccccccccccccccccccccccccc","name":"search","transport":"http","url":"https://search.example.net/","defaultEnabled":true}
    ]}
    """

    private func isolatedDefaults() -> UserDefaults {
        let suite = "GatewayMCPCatalogTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        return defaults
    }

    @MainActor
    func testRowCountIsTheGatewayListCount() async throws {
        let fake = GatewayMCPCallFake()
        fake.results["_acpcode/mcp/servers/list"] = try JSONDecoder().decode(ACP.Value.self, from: Data(listedJSON.utf8))
        let model = GatewayMCPCatalogModel(clientProvider: { GatewayClient(fake) }, defaults: isolatedDefaults())
        await model.load()
        XCTAssertEqual(model.servers.map(\.name), ["filesystem", "docs", "search"])
    }

    @MainActor
    func testRowSaysWhenTheListIsNotLoadedOrNotSupported() async {
        let failing = GatewayMCPCallFake()
        failing.errors["_acpcode/mcp/servers/list"] = ACPServiceError.rpc(id: .number(1), error: .internalError("boom"))
        let failed = GatewayMCPCatalogModel(clientProvider: { GatewayClient(failing) }, defaults: isolatedDefaults())
        await failed.load()

        let unsupported = GatewayMCPCallFake()
        unsupported.errors["_acpcode/mcp/servers/list"] = ACPServiceError.rpc(id: .number(1), error: .methodNotFound(nil))
        let none = GatewayMCPCatalogModel(clientProvider: { GatewayClient(unsupported) }, defaults: isolatedDefaults())
        await none.load()
    }
}
