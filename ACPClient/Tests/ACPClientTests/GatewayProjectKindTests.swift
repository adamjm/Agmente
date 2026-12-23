import XCTest
import ACP
@testable import ACPClient

/// The project `kind` the gateway sends for the productivity workspace (D-138, FR-52). An ordinary project has
/// no kind field, so every decoding below must leave an ordinary project unmarked.
final class GatewayProjectKindTests: XCTestCase {
    private func decode(_ object: [String: ACP.Value]) throws -> GatewayProject {
        let data = try JSONEncoder().encode(ACP.Value.object(object))
        return try JSONDecoder().decode(GatewayProject.self, from: data)
    }

    private func base(_ extra: [String: ACP.Value] = [:]) -> [String: ACP.Value] {
        var object: [String: ACP.Value] = [
            "id": .string("p1"), "name": .string("Work"), "path": .string("/srv/work"),
        ]
        for (key, value) in extra { object[key] = value }
        return object
    }

    func testAProductivityWorkspaceDecodesItsKind() throws {
        let project = try decode(base(["kind": .string("productivity")]))
        XCTAssertEqual(project.kind, "productivity")
        XCTAssertTrue(project.isProductivityWorkspace)
    }

    func testAnOrdinaryProjectWithNoKindFieldIsNotAWorkspace() throws {
        let project = try decode(base())
        XCTAssertNil(project.kind)
        XCTAssertFalse(project.isProductivityWorkspace)
    }

    func testAnEmptyKindIsTreatedAsNoKind() throws {
        let project = try decode(base(["kind": .string("")]))
        XCTAssertNil(project.kind)
        XCTAssertFalse(project.isProductivityWorkspace)
    }

    func testAnUnknownKindIsKeptAndIsNotTheWorkspace() throws {
        let project = try decode(base(["kind": .string("something-new")]))
        XCTAssertEqual(project.kind, "something-new")
        XCTAssertFalse(project.isProductivityWorkspace)
    }
}
