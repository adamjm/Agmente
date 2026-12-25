import XCTest
import ACPClient
@testable import ACPCode

// The artifacts list (FR-87): grouped by turn, the latest turn first, newest file first inside a turn, and the
// scope sent to the gateway (a session or a run).

@MainActor
final class ArtifactsModelTests: XCTestCase {
    private func artifact(_ path: String, turn: Int?, modified: String?) -> GatewayArtifact {
        GatewayArtifact(path: path, size: 10, modified: modified, turn: turn)
    }

    func testGroupsByTurnLatestFirstWithNewestFileFirst() {
        let groups = ArtifactsModel.group([
            artifact("a.md", turn: 1, modified: "2026-12-25T10:00:00Z"),
            artifact("b.md", turn: 2, modified: "2026-12-25T11:00:00Z"),
            artifact("c.md", turn: 2, modified: "2026-12-25T12:00:00Z"),
            artifact("loose.md", turn: nil, modified: nil),
        ])
        XCTAssertEqual(groups.map(\.turn), [2, 1, nil])
        XCTAssertEqual(groups[0].artifacts.map(\.path), ["c.md", "b.md"])
        XCTAssertEqual(groups[1].artifacts.map(\.path), ["a.md"])
        XCTAssertEqual(groups[2].artifacts.map(\.path), ["loose.md"])
    }

    func testEqualTimesSortByPath() {
        let groups = ArtifactsModel.group([
            artifact("z.txt", turn: 1, modified: nil),
            artifact("a.txt", turn: 1, modified: nil),
        ])
        XCTAssertEqual(groups.first?.artifacts.map(\.path), ["a.txt", "z.txt"])
    }

    func testASessionScopeAsksTheGatewayBySessionAndKeepsTheProject() async {
        let source = FakeProjectFileSource()
        source.artifactList = GatewayArtifactList(projectId: "p9", artifacts: [artifact("out.csv", turn: 1, modified: nil)])
        let model = ArtifactsModel(scope: .session("s1"), source: source)

        await model.load()
        XCTAssertEqual(source.artifactScopes.first?.sessionId, "s1")
        XCTAssertNil(source.artifactScopes.first?.runId)
        XCTAssertEqual(model.projectId, "p9", "the project comes from the answer, for the preview")
        XCTAssertEqual(model.groups.count, 1)
    }

    func testARunScopeAsksByRunId() async {
        let source = FakeProjectFileSource()
        let model = ArtifactsModel(scope: .run("run-7"), source: source)

        await model.load()
        XCTAssertNil(source.artifactScopes.first?.sessionId)
        XCTAssertEqual(source.artifactScopes.first?.runId, "run-7")
    }

    func testAFailureIsShownAsTextWithNoGroups() async {
        let source = FakeProjectFileSource()
        source.artifactError = GatewayError.rpc(code: -32000, message: "Files are not enabled.")
        let model = ArtifactsModel(scope: .session("s1"), source: source)

        await model.load()
        XCTAssertEqual(model.errorText, "Files are not enabled.")
        XCTAssertTrue(model.groups.isEmpty)
    }
}
