import XCTest
@testable import ACPClient

/// The gateway's runner list in initialize (D-168): mcpProxy says a coding session on the runner gets
/// gateway servers through the proxy. An older gateway does not send it, so the default is false.
final class GatewayRunnerTests: XCTestCase {
    private func decode(_ json: String) throws -> GatewayRunner {
        try JSONDecoder().decode(GatewayRunner.self, from: Data(json.utf8))
    }

    func testMcpProxyTrueIsDecoded() throws {
        let runner = try decode(#"{"id":"claude","name":"Claude","isolation":"none","productivity":false,"mcpProxy":true}"#)
        XCTAssertEqual(runner.id, "claude")
        XCTAssertEqual(runner.name, "Claude")
        XCTAssertTrue(runner.mcpProxy)
    }

    func testMcpProxyFalseIsDecoded() throws {
        let runner = try decode(#"{"id":"bob","name":"Bob","isolation":"container","productivity":false,"mcpProxy":false}"#)
        XCTAssertFalse(runner.mcpProxy)
    }

    func testMissingMcpProxyDefaultsToFalse() throws {
        let runner = try decode(#"{"id":"default","name":"default","isolation":"none","productivity":false}"#)
        XCTAssertFalse(runner.mcpProxy, "a gateway that does not send mcpProxy must read as false")
    }

    func testInitDefaultsToFalse() {
        XCTAssertFalse(GatewayRunner(id: "x", name: "X").mcpProxy)
        XCTAssertTrue(GatewayRunner(id: "x", name: "X", mcpProxy: true).mcpProxy)
    }
}
