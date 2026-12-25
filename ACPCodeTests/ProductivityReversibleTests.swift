import Foundation
import Testing
import ACP
import ACPClient
@testable import ACPCode

/// The "Can be undone" flag on the Tool rules screen and in what is saved (gateway `reversible`, D-140).
/// A tool that is not reversible cannot be Runs, and a gateway that does not report the flag is not held to it.
@MainActor
struct ProductivityReversibleTests {

    private func loaded(reporting: Set<String>?) async -> (ToolRulesModel, ToolsTestService) {
        let service = ToolsTestService()
        service.reportingReversible = reporting
        let model = ToolRulesModel(service: service, serverId: "mail", gate: OpenProductivityGate())
        await model.load()
        return (model, service)
    }

    @Test func runsIsBlockedForAToolThatIsNotReversible() async {
        let (model, _) = await loaded(reporting: [])
        #expect(model.canRun("create_draft") == false)
        #expect(model.allowedRules("create_draft") == [.asks, .off])
        #expect(model.disabledReason("create_draft", .runs) == "Not marked as reversible")
        #expect(model.setRule(.runs, for: "create_draft") == false)
        #expect(model.rule("create_draft") != .runs)
    }

    @Test func aReversibleToolCanRun() async {
        let (model, _) = await loaded(reporting: ["create_draft"])
        #expect(model.canRun("create_draft"))
        #expect(model.setRule(.runs, for: "create_draft"))
        #expect(model.rule("create_draft") == .runs)
    }

    @Test func aGatewayThatDoesNotReportTheFlagDoesNotBlockRuns() async {
        let (model, _) = await loaded(reporting: nil)
        #expect(model.canRun("create_draft"))
        #expect(model.setRule(.runs, for: "create_draft"))
    }

    @Test func turningReversibleOnMakesTheChangeSavable() async {
        let (model, _) = await loaded(reporting: [])
        #expect(model.hasUnsavedChanges == false)
        #expect(model.setReversible(true, for: "create_draft"))
        #expect(model.reversible("create_draft"))
        #expect(model.hasUnsavedChanges)
        #expect(model.canSave)
    }

    @Test func turningReversibleOffWhileRunsDropsTheRuleToAsks() async {
        let (model, _) = await loaded(reporting: ["create_draft"])
        #expect(model.setRule(.runs, for: "create_draft"))
        #expect(model.setReversible(false, for: "create_draft"))
        #expect(model.rule("create_draft") == .asks)
    }

    @Test func movingAToolBetweenClassesResetsReversibleAndDropsRuns() async {
        let (model, _) = await loaded(reporting: ["create_draft"])
        #expect(model.setRule(.runs, for: "create_draft"))
        #expect(model.moveTool("create_draft"))
        #expect(model.reversible("create_draft") == false)
        #expect(model.rule("create_draft") == .asks)
    }

    @Test func aSavedReversibleFlagIsWhatTheServiceReceives() async {
        let (model, service) = await loaded(reporting: [])
        #expect(model.setReversible(true, for: "create_draft"))
        #expect(await model.save())
        let saved = service.savedCalls.last?.tools.first { $0.name == "create_draft" }
        #expect(saved?.reversible == true)
    }

    @Test func aNonReportingGatewayShowsNoControlState() async {
        let (model, _) = await loaded(reporting: nil)
        #expect(model.reportsReversible("create_draft") == false)
    }
}

/// What the gateway service sends for `reversible`, and how its refusals reach the screens.
@MainActor
struct GatewayReversibleServiceTests {

    private func rulesRead(reporting: Bool, reversible: Bool = false, rule: String = "off") -> FakeWorkspaceCaller {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/mcp/rules/list") { _ in
            .object(["servers": .array([.object([
                "id": .string("srv1"), "name": .string("mail"), "state": .string("ok"),
                "counts": .object(["runs": .int(0), "asks": .int(0), "off": .int(1)]),
                "toReview": .int(0), "usedBy": .array([]),
            ])])])
        }
        caller.on("_acpcode/mcp/rules/get") { _ in
            var tool: [String: ACP.Value] = [
                "name": .string("archive"), "title": .string("Archive"), "class": .string("change"),
                "rule": .string(rule), "schemaHash": .string("h-archive"), "reviewed": .bool(true),
            ]
            if reporting { tool["reversible"] = .bool(reversible) }
            return .object(["revision": .int(4), "tools": .array([.object(tool)])])
        }
        caller.on("_acpcode/mcp/rules/set") { _ in .object(["revision": .int(5)]) }
        return caller
    }

    private func makeService(_ caller: FakeWorkspaceCaller) -> GatewayProductivityService {
        GatewayProductivityService(workspace: GatewayWorkspace(caller), isCurrent: { true }, startSession: { _ in "s" })
    }

    private func archive(_ service: GatewayProductivityService, rule: ProdRule, reversible: Bool) async throws -> ProdTool {
        var tool = try #require(try await service.servers().first?.tools.first)
        tool.rule = rule
        tool.reversible = reversible
        return tool
    }

    @Test func savingSendsTheFlagExplicitlyWhenTheGatewayReportsIt() async throws {
        let caller = rulesRead(reporting: true, reversible: false, rule: "asks")
        let service = makeService(caller)
        let picked = try await archive(service, rule: .asks, reversible: true)
        try await service.saveRules(serverId: "srv1", tools: [picked])
        let item = caller.params(of: "_acpcode/mcp/rules/set").first.flatMap { $0 }?["tools"]?.arrayValue?.first
        #expect(item?["reversible"]?.boolValue == true)
        #expect(item?["reviewedHash"]?.stringValue == "h-archive")
    }

    @Test func turningTheFlagOnWhileTheRuleStaysOffSendsTheReviewedHash() async throws {
        let caller = rulesRead(reporting: true, reversible: false, rule: "off")
        let service = makeService(caller)
        let picked = try await archive(service, rule: .off, reversible: true)
        try await service.saveRules(serverId: "srv1", tools: [picked])
        let item = caller.params(of: "_acpcode/mcp/rules/set").first.flatMap { $0 }?["tools"]?.arrayValue?.first
        #expect(item?["reversible"]?.boolValue == true)
        #expect(item?["reviewedHash"]?.stringValue == "h-archive")
    }

    /// The client refuses a `reversible: true` without a reviewed hash, so an unchanged mark must not be sent.
    @Test func turningAReversibleToolOffSendsNoFlagAndIsNotBlocked() async throws {
        let caller = rulesRead(reporting: true, reversible: true, rule: "runs")
        let service = makeService(caller)
        let picked = try await archive(service, rule: .off, reversible: true)
        try await service.saveRules(serverId: "srv1", tools: [picked])
        let item = caller.params(of: "_acpcode/mcp/rules/set").first.flatMap { $0 }?["tools"]?.arrayValue?.first
        #expect(item?["rule"]?.stringValue == "off")
        #expect(item?["reversible"] == nil)
    }

    @Test func aRuleChangeDoesNotResendTheMarkThisScreenReadEarlier() async throws {
        let caller = rulesRead(reporting: true, reversible: true, rule: "runs")
        let service = makeService(caller)
        let picked = try await archive(service, rule: .asks, reversible: true)
        try await service.saveRules(serverId: "srv1", tools: [picked])
        let item = caller.params(of: "_acpcode/mcp/rules/set").first.flatMap { $0 }?["tools"]?.arrayValue?.first
        #expect(item?["rule"]?.stringValue == "asks")
        #expect(item?["reversible"] == nil)
    }

    @Test func aMarkSetAgainAfterAClassChangeIsSentWithTheReviewedHash() async throws {
        let caller = rulesRead(reporting: true, reversible: true, rule: "off")
        let service = makeService(caller)
        var picked = try await archive(service, rule: .off, reversible: true)
        picked.toolClass = .read
        try await service.saveRules(serverId: "srv1", tools: [picked])
        let item = caller.params(of: "_acpcode/mcp/rules/set").first.flatMap { $0 }?["tools"]?.arrayValue?.first
        #expect(item?["class"]?.stringValue == "read")
        #expect(item?["reversible"]?.boolValue == true)
        #expect(item?["reviewedHash"]?.stringValue == "h-archive")
    }

    @Test func runsOnAToolThatIsNotReversibleIsRefusedBeforeAnyCall() async throws {
        let caller = rulesRead(reporting: true, reversible: false, rule: "off")
        let service = makeService(caller)
        let picked = try await archive(service, rule: .runs, reversible: false)
        await #expect(throws: ProductivityError.refused("Only a tool that can be undone can run without asking. Mark it as reversible first.")) {
            try await service.saveRules(serverId: "srv1", tools: [picked])
        }
        #expect(caller.params(of: "_acpcode/mcp/rules/set").isEmpty)
    }

    @Test func anOlderGatewayGetsNoFlagAtAll() async throws {
        let caller = rulesRead(reporting: false, rule: "off")
        let service = makeService(caller)
        let picked = try await archive(service, rule: .runs, reversible: false)
        try await service.saveRules(serverId: "srv1", tools: [picked])
        let item = caller.params(of: "_acpcode/mcp/rules/set").first.flatMap { $0 }?["tools"]?.arrayValue?.first
        #expect(item?["rule"]?.stringValue == "runs")
        #expect(item?["reversible"] == nil)
    }

    @Test func aGatewayRefusalOfIrreversibleRunsShowsAClearMessage() async throws {
        let caller = rulesRead(reporting: true, reversible: true, rule: "off")
        caller.on("_acpcode/mcp/rules/set") { _ in throw GatewayProductivityError.irreversibleRuns }
        let service = makeService(caller)
        let picked = try await archive(service, rule: .runs, reversible: true)
        await #expect(throws: ProductivityError.refused("Only a tool that can be undone can run without asking. Mark it as reversible first.")) {
            try await service.saveRules(serverId: "srv1", tools: [picked])
        }
    }

    @Test func anActRefusalForAnIrreversibleToolNamesTheFixAndIsNotAnUnconfirmedTask() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/act") { _ in
            throw GatewayProductivityError.rpc(code: -32001, message: "irreversible", reason: "irreversible")
        }
        let service = makeService(caller)
        let text = "Mark this tool as reversible on your Mac or in Tools to use it."
        await #expect(throws: ProductivityError.refused(text)) {
            _ = try await service.addTask(title: "Call", clientId: UUID())
        }
        let error = ProductivityError.refused(text)
        #expect(productivityCanRetrySameId(error) == false)
        #expect(error.message != ProductivityError.unconfirmed.message)
    }
}
