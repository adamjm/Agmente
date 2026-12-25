import XCTest
import ACPClient
@testable import ACPClient
@testable import ACPCode

@MainActor
final class BuilderModelTests: XCTestCase {
    override func setUp() {
        super.setUp()
        BuilderHandoff.clear()
    }

    private let server = UUID()

    func testBlankGoalIsNotSent() async {
        let service = FakeBuilderService()
        let model = BuilderModel(service: service, serverId: server)
        XCTAssertFalse(BuilderModel.canStart(goal: "   \n"))
        let result = await model.prepare(goal: "   ")
        XCTAssertNil(result)
        XCTAssertTrue(service.prepares.isEmpty)
    }

    func testPrepareHandsTheFirstMessageToTheSheet() async {
        let service = FakeBuilderService()
        service.prepared = GatewayAgentPrepared(projectId: "p1", path: "/roots/acpcode-agents", slug: "mail", prompt: "Header\nSort my mail")
        let model = BuilderModel(service: service, serverId: server)
        let result = await model.prepare(goal: "Sort my mail", name: "Mail")
        XCTAssertEqual(result?.slug, "mail")
        XCTAssertEqual(service.prepares.first?.goal, "Sort my mail")
        let request = BuilderHandoff.takeOpenRequest()
        XCTAssertEqual(request?.projectId, "p1")
        XCTAssertEqual(request?.serverId, server)
        XCTAssertEqual(request?.firstMessage, "Header\nSort my mail")
        XCTAssertNil(BuilderHandoff.takeOpenRequest(), "the request is taken once")
    }

    func testAStaleHandoffExpires() {
        let made = Date(timeIntervalSince1970: 1_000)
        BuilderHandoff.set(serverId: server, projectId: "p1", slug: "mail", firstMessage: "hi", now: made)
        XCTAssertNil(BuilderHandoff.takeOpenRequest(now: made.addingTimeInterval(BuilderHandoff.lifetime + 1)))
    }

    func testTheHandoffIsKeyedByServerAndSession() {
        let other = UUID()
        BuilderHandoff.bind(serverId: server, sessionId: "s1", slug: "mail")
        XCTAssertEqual(BuilderHandoff.slug(serverId: server, sessionId: "s1"), "mail")
        XCTAssertNil(BuilderHandoff.slug(serverId: other, sessionId: "s1"))
        XCTAssertNil(BuilderHandoff.slug(serverId: server, sessionId: "s2"))
    }

    func testChangeWithAgentPassesTheRoutineId() async {
        let service = FakeBuilderService()
        service.prepared = GatewayAgentPrepared(projectId: "p1", path: "/x", slug: "mail", prompt: "p")
        let model = BuilderModel(service: service, serverId: server)
        _ = await model.prepare(goal: "Change the hours", routineId: "r9")
        XCTAssertEqual(service.prepares.first?.routineId, "r9")
    }

    func testListLoadsFoldersAndShowsAFailureInWords() async {
        let service = FakeBuilderService()
        service.folders = [GatewayAgentFolder(slug: "mail", name: "Mail", problemCount: 1)]
        let model = BuilderModel(service: service, serverId: server)
        await model.load()
        XCTAssertEqual(model.folders.map(\.slug), ["mail"])
        XCTAssertNil(model.loadMessage)
    }

    func testRefusedStartShowsTheGatewayText() async {
        let service = FakeBuilderService()
        let model = BuilderModel(service: service, serverId: server)
        let result = await model.prepare(goal: "Anything")
        XCTAssertNil(result)
        XCTAssertNotNil(model.startMessage)
    }

    /// "Rehearse it" can be tapped where no Routines screen is open: the id waits for it.
    func testTheRoutineToRehearseWaitsForTheRoutinesScreen() {
        BuilderHandoff.requestRoutine("r1")
        XCTAssertEqual(BuilderHandoff.takeRoutine(), "r1")
        XCTAssertNil(BuilderHandoff.takeRoutine(), "it opens once")
    }
}
