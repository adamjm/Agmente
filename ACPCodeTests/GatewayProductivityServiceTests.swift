import Foundation
import XCTest
import ACP
import ACPClient
@testable import ACPCode

/// The gateway productivity service (plan 11.6, 11.7, 12.7): what reaches the gateway, and what the screens get back.
/// The fake records every call, so each test can check the exact parameters the gateway would see.
final class FakeWorkspaceCaller: GatewayCalling, @unchecked Sendable {
    private let lock = NSLock()
    private var handlers: [String: (ACP.Value?) throws -> ACP.Value] = [:]
    private var recorded: [(method: String, params: ACP.Value?)] = []

    func on(_ method: String, _ handler: @escaping (ACP.Value?) throws -> ACP.Value) {
        lock.lock()
        handlers[method] = handler
        lock.unlock()
    }

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        lock.lock()
        recorded.append((method, params))
        let handler = handlers[method]
        lock.unlock()
        guard let handler else { throw GatewayProductivityError.notAvailable }
        return try handler(params)
    }

    /// Runs a handler without recording the call.
    func gatewayCallNow(_ method: String) throws -> ACP.Value {
        lock.lock()
        let handler = handlers[method]
        lock.unlock()
        guard let handler else { throw GatewayProductivityError.notAvailable }
        return try handler(nil)
    }

    /// The params of every call to `method`, in order.
    func params(of method: String) -> [ACP.Value?] {
        lock.lock()
        defer { lock.unlock() }
        return recorded.filter { $0.method == method }.map(\.params)
    }

    var methods: [String] {
        lock.lock()
        defer { lock.unlock() }
        return recorded.map(\.method)
    }
}

@MainActor
final class GatewayProductivityServiceTests: XCTestCase {

    private func makeService(
        _ caller: FakeWorkspaceCaller,
        isCurrent: @escaping () -> Bool = { true },
        start: @escaping (GatewayProductivityService.StartRequest) async throws -> String = { _ in "session-1" }
    ) -> GatewayProductivityService {
        GatewayProductivityService(workspace: GatewayWorkspace(caller), isCurrent: isCurrent, startSession: start)
    }

    private func proposalRow(
        id: String = "p1",
        args: ACP.Value? = .object(["to": .string("priya@example.com"), "body": .string("Hi")]),
        state: String = "pending",
        rehearsal: Bool = false,
        tool: String = "send_message",
        serverId: String = "abc123"
    ) -> ACP.Value {
        var row: [String: ACP.Value] = [
            "id": .string(id), "state": .string(state), "runId": .string("r1"), "routineId": .string("rt1"),
            "sessionId": .string("s1"), "serverId": .string(serverId), "tool": .string(tool), "revision": .int(2),
            "argsHash": .string("hash-1"), "summary": .string("Reply to Priya"), "rehearsal": .bool(rehearsal),
            "created": .string("2026-12-23T07:00:00Z"), "expires": .string("2099-01-01T00:00:00Z"),
        ]
        if let args { row["args"] = args }
        return .object(row)
    }

    private func assertFails(
        _ check: (ProductivityError?) -> Bool,
        _ body: () async throws -> Void,
        file: StaticString = #filePath,
        line: UInt = #line
    ) async {
        do {
            try await body()
            XCTFail("expected the call to fail", file: file, line: line)
        } catch {
            XCTAssertTrue(check(error as? ProductivityError), "unexpected error \(error)", file: file, line: line)
        }
    }

    // MARK: First message

    func testSendPromptSendsTheTextToTheSession() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/sessions/prompt") { _ in .object(["turnId": .string("t1"), "status": .string("accepted")]) }
        try await makeService(caller).sendPrompt(sessionId: "s1", text: "Plan Thursday")
        let sent = caller.params(of: "_acpcode/sessions/prompt").first.flatMap { $0 }
        XCTAssertEqual(sent?["sessionId"]?.stringValue, "s1")
        XCTAssertEqual(sent?["prompt"]?.arrayValue?.first?["text"]?.stringValue, "Plan Thursday")
    }

    func testSendPromptToASessionAlreadyRunningItCountsAsSent() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/sessions/prompt") { _ in throw GatewayError.rpc(code: -32010, message: "busy") }
        try await makeService(caller).sendPrompt(sessionId: "s1", text: "Plan Thursday")
    }

    func testAPromptWithNoAnswerIsNotCalledUnsent() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/sessions/prompt") { _ in throw GatewayError.disconnected }
        await assertFails({ $0 == .refused(GatewayProductivityService.promptUnknownText) }) {
            try await makeService(caller).sendPrompt(sessionId: "s1", text: "Plan Thursday")
        }
    }

    func testARefusedPromptSaysItWasNotSent() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/sessions/prompt") { _ in throw GatewayError.rpc(code: -32000, message: "agent unavailable") }
        await assertFails({ $0 == .refused("Your message wasn't sent. agent unavailable") }) {
            try await makeService(caller).sendPrompt(sessionId: "s1", text: "Plan Thursday")
        }
    }

    func testSendPromptOnAnotherConnectionSendsNothing() async {
        let caller = FakeWorkspaceCaller()
        await assertFails({ _ in true }) {
            try await makeService(caller, isCurrent: { false }).sendPrompt(sessionId: "s1", text: "Plan Thursday")
        }
        XCTAssertTrue(caller.methods.isEmpty)
    }

    // MARK: Approval

    func testApproveSendsTheHashTheOwnerSawAndReportsExecuted() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/proposals/approve") { _ in
            .object(["results": .array([.object(["id": .string("p1"), "state": .string("executed")])])])
        }
        let state = try await makeService(caller).approve(id: "p1", argsHash: "hash-1")
        XCTAssertEqual(state, .executed)
        let sent = caller.params(of: "_acpcode/proposals/approve").first.flatMap { $0 }
        XCTAssertEqual(sent?["items"]?.arrayValue?.first?["argsHash"]?.stringValue, "hash-1")
        XCTAssertEqual(sent?["items"]?.arrayValue?.first?["id"]?.stringValue, "p1")
    }

    func testAnInProgressCallIsNotReportedAsSent() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/proposals/approve") { _ in
            .object(["results": .array([.object(["id": .string("p1"), "state": .string("pending"), "reason": .string("in_progress")])])])
        }
        let state = try await makeService(caller).approve(id: "p1", argsHash: "hash-1")
        XCTAssertEqual(state, .executing)
        XCTAssertNotEqual(state, .executed)
    }

    func testAChangedProposalIsReportedAndNothingElseIsSaid() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/proposals/approve") { _ in
            .object(["results": .array([.object(["id": .string("p1"), "state": .string("pending"), "reason": .string("changed")])])])
        }
        await assertFails({ $0 == .changed }) {
            _ = try await makeService(caller).approve(id: "p1", argsHash: "hash-1")
        }
    }

    func testApproveOnAnotherConnectionSendsNothing() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/proposals/approve") { _ in .object(["results": .array([])]) }
        await assertFails({ if case .refused = $0 { return true } else { return false } }) {
            _ = try await makeService(caller, isCurrent: { false }).approve(id: "p1", argsHash: "hash-1")
        }
        XCTAssertTrue(caller.params(of: "_acpcode/proposals/approve").isEmpty)
    }

    func testApproveWithoutTheGatewayIsOffline() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/proposals/approve") { _ in throw GatewayProductivityError.disconnected }
        await assertFails({ $0 == .offline }) {
            _ = try await makeService(caller).approve(id: "p1", argsHash: "hash-1")
        }
    }

    func testAGatewayWithoutTheBlockIsUnavailable() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/mcp/rules/list") { _ in throw GatewayProductivityError.notAvailable }
        await assertFails({ $0 == .unavailable }) {
            _ = try await makeService(caller).toolsServers().map(\.server)
        }
    }

    // MARK: Proposals

    func testPendingProposalsNameTheToolAndListNestedArguments() async throws {
        let caller = FakeWorkspaceCaller()
        let nested: ACP.Value = .object(["to": .string("priya@example.com"), "body": .string("Hi"), "opts": .object(["x": .int(1)])])
        caller.on("_acpcode/proposals/list") { _ in .object(["proposals": .array([self.proposalRow(args: nested)])]) }
        let proposals = try await makeService(caller).pendingProposals()
        let proposal = try XCTUnwrap(proposals.first)
        XCTAssertEqual(proposal.approveLabel, "Run send_message")
        XCTAssertEqual(proposal.verb, .runTool)
        XCTAssertEqual(Set(proposal.arguments.map(\.key)), ["to", "body", "opts.x"])
        XCTAssertNil(proposal.blockReason)
        XCTAssertEqual(proposal.argsHash, "hash-1")
    }

    func testARehearsalAndAProposalWithoutItsArgumentsCannotBeApproved() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/proposals/list") { _ in
            .object(["proposals": .array([
                self.proposalRow(id: "rehearsal", rehearsal: true),
                self.proposalRow(id: "gone", args: nil),
            ])])
        }
        let proposals = try await makeService(caller).pendingProposals()
        XCTAssertEqual(proposals.count, 2)
        XCTAssertNotNil(proposals[0].blockReason)
        XCTAssertNotNil(proposals[1].blockReason)
    }

    func testAnUnknownProposalStateIsNeverApprovable() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/proposals/get") { _ in .object(["proposal": self.proposalRow(state: "something-new")]) }
        let proposal = try await makeService(caller).proposal(id: "p1")
        XCTAssertEqual(proposal.state, .unknown)
    }

    func testEditRefusesNestedValuesAndSendsNothing() async {
        let caller = FakeWorkspaceCaller()
        let nested: ACP.Value = .object(["to": .string("a"), "opts": .object(["x": .int(1)])])
        caller.on("_acpcode/proposals/get") { _ in .object(["proposal": self.proposalRow(args: nested)]) }
        caller.on("_acpcode/proposals/edit") { _ in .object(["proposal": self.proposalRow()]) }
        await assertFails({ if case .refused = $0 { return true } else { return false } }) {
            _ = try await makeService(caller).edit(id: "p1", argsHash: "hash-1", arguments: [
                ProdProposal.Argument(key: "to", value: "b"),
            ])
        }
        XCTAssertTrue(caller.params(of: "_acpcode/proposals/edit").isEmpty)
    }

    func testEditSendsOnlyTheValuesThatChanged() async throws {
        let caller = FakeWorkspaceCaller()
        let args: ACP.Value = .object(["to": .string("a"), "body": .string("b")])
        caller.on("_acpcode/proposals/get") { _ in .object(["proposal": self.proposalRow(args: args)]) }
        caller.on("_acpcode/proposals/edit") { _ in .object(["proposal": self.proposalRow(args: args)]) }
        _ = try await makeService(caller).edit(id: "p1", argsHash: "hash-1", arguments: [
            ProdProposal.Argument(key: "to", value: "a"),
            ProdProposal.Argument(key: "body", value: "c"),
        ])
        let sent = caller.params(of: "_acpcode/proposals/edit").first.flatMap { $0 }
        XCTAssertEqual(sent?["argsHash"]?.stringValue, "hash-1")
        XCTAssertEqual(sent?["args"]?["to"]?.stringValue, "a")
        XCTAssertEqual(sent?["args"]?["body"]?.stringValue, "c")
    }

    // MARK: Tool rules

    private func serversRead(revision: Int = 4) -> FakeWorkspaceCaller {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/mcp/rules/list") { _ in
            .object(["servers": .array([.object([
                "id": .string("srv1"), "name": .string("Mail"), "state": .string("unknown"),
                "counts": .object(["runs": .int(0), "asks": .int(0), "off": .int(2)]),
                "toReview": .int(1), "usedBy": .array([]),
            ])])])
        }
        caller.on("_acpcode/mcp/rules/get") { _ in
            .object([
                "revision": .int(revision),
                "tools": .array([
                    .object(["name": .string("read_mail"), "title": .string("Read mail"), "choice": .string("off"),
                             "canAllow": .bool(true), "schemaHash": .string("h-read"), "isNew": .bool(false)]),
                    .object(["name": .string("send_mail"), "title": .string("Send mail"), "choice": .string("off"),
                             "canAllow": .bool(false), "schemaHash": .string("h-send"), "isNew": .bool(true)]),
                ]),
            ])
        }
        caller.on("_acpcode/mcp/rules/set") { _ in .object(["revision": .int(revision + 1)]) }
        return caller
    }

    func testRuleSaveSendsTheRevisionAndTheHashTheOwnerRead() async throws {
        let caller = serversRead(revision: 4)
        let service = makeService(caller)
        let servers = try await service.toolsServers().map(\.server)
        XCTAssertEqual(servers.first?.toReview, 1)
        let read = try XCTUnwrap(servers.first?.tools.first { $0.name == "read_mail" })
        var picked = read
        picked.rule = .runs
        picked.allowReason = .reads
        try await service.saveRules(serverId: "srv1", tools: [picked])
        let sent = caller.params(of: "_acpcode/mcp/rules/set").first.flatMap { $0 }
        XCTAssertEqual(sent?["revision"]?.intValue, 4)
        let change = sent?["tools"]?.arrayValue?.first
        XCTAssertEqual(change?["name"]?.stringValue, "read_mail")
        XCTAssertEqual(change?["choice"]?.stringValue, "allow")
        XCTAssertEqual(change?["because"]?.stringValue, "reads")
        XCTAssertEqual(change?["reviewedHash"]?.stringValue, "h-read")
    }

    func testASendToolCannotBeSavedAsRunsAndNothingIsSent() async throws {
        let caller = serversRead()
        let service = makeService(caller)
        let read = try await service.toolsServers().map(\.server)
        var picked = try XCTUnwrap(read.first?.tools.first { $0.name == "send_mail" })
        picked.rule = .runs
        await assertFails({ if case .refused = $0 { return true } else { return false } }) {
            try await service.saveRules(serverId: "srv1", tools: [picked])
        }
        XCTAssertTrue(caller.params(of: "_acpcode/mcp/rules/set").isEmpty)
    }

    func testANewToolAcceptedAsOffIsMarkedReviewedWithTheHashShown() async throws {
        let caller = serversRead()
        let service = makeService(caller)
        let tools = try await service.toolsServers().map(\.server).first?.tools ?? []
        try await service.saveRules(serverId: "srv1", tools: tools)
        let changes = caller.params(of: "_acpcode/mcp/rules/set").first.flatMap { $0 }?["tools"]?.arrayValue
        XCTAssertEqual(changes?.map { $0["name"]?.stringValue }, ["send_mail"])
        XCTAssertEqual(changes?.first?["choice"]?.stringValue, "off")
        XCTAssertEqual(changes?.first?["reviewedHash"]?.stringValue, "h-send")
    }

    func testAScreenOlderThanTheLastReadCannotSave() async throws {
        let caller = serversRead(revision: 4)
        let service = makeService(caller)
        var shown = try await service.toolsServers().map(\.server).first?.tools ?? []
        shown[0].rule = .runs
        let newer = serversRead(revision: 5)
        caller.on("_acpcode/mcp/rules/get") { _ in try newer.gatewayCallNow("_acpcode/mcp/rules/get") }
        _ = try await service.toolsServers().map(\.server)
        await assertFails({ $0 == .staleVersion }) {
            try await service.saveRules(serverId: "srv1", tools: shown)
        }
        XCTAssertTrue(caller.params(of: "_acpcode/mcp/rules/set").isEmpty)
    }

    func testARoundedNumberCannotBeApproved() async throws {
        let caller = FakeWorkspaceCaller()
        // The gateway hashed text this phone did not decode back to the same number.
        let args: ACP.Value = .object(["amount": .double(1.5)])
        caller.on("_acpcode/proposals/get") { _ in .object(["proposal": self.proposalRow(args: args)]) }
        let proposal = try await makeService(caller).proposal(id: "p1")
        XCTAssertNotNil(proposal.blockReason)
    }

    private var rulesSet: String { "_acpcode/mcp/rules/set" }

    private func readMail(_ service: GatewayProductivityService) async throws -> ProdTool {
        let servers = try await service.toolsServers().map(\.server)
        return try XCTUnwrap(servers.first?.tools.first { $0.name == "read_mail" })
    }

    func testAllowWithoutAReasonIsRefusedOnThePhone() async throws {
        let caller = serversRead()
        let service = makeService(caller)
        var picked = try await readMail(service)
        picked.rule = .runs
        await assertFails({ if case .refused = $0 { return true } else { return false } }) {
            try await service.saveRules(serverId: "srv1", tools: [picked])
        }
        XCTAssertTrue(caller.params(of: rulesSet).isEmpty)
    }

    func testAToolTheGatewayDoesNotOfferForAllowIsNeverSentAsAllow() async throws {
        let caller = serversRead()
        let service = makeService(caller)
        let servers = try await service.toolsServers().map(\.server)
        var picked = try XCTUnwrap(servers.first?.tools.first { $0.name == "send_mail" })
        picked.rule = .runs
        picked.allowReason = .reads
        await assertFails({ if case .refused = $0 { return true } else { return false } }) {
            try await service.saveRules(serverId: "srv1", tools: [picked])
        }
        XCTAssertTrue(caller.params(of: rulesSet).isEmpty)
    }

    func testAHashThatIsNotTheOneShownSendsNothing() async throws {
        let caller = serversRead()
        let service = makeService(caller)
        var picked = try await readMail(service)
        picked.rule = .asks
        picked.schemaHash = "h-other"
        await assertFails({ $0 == .staleVersion }) {
            try await service.saveRules(serverId: "srv1", tools: [picked])
        }
        XCTAssertTrue(caller.params(of: rulesSet).isEmpty)
    }

    func testOffOnAReviewedToolSendsNoHashAndAnUnchangedChoiceSendsNothing() async throws {
        let caller = serversRead()
        let service = makeService(caller)
        var picked = try await readMail(service)
        try await service.saveRules(serverId: "srv1", tools: [picked])
        XCTAssertTrue(caller.params(of: rulesSet).isEmpty, "off stays off: nothing to send")
        picked.rule = .asks
        try await service.saveRules(serverId: "srv1", tools: [picked])
        picked.rule = .off
        picked.revision = 5
        try await service.saveRules(serverId: "srv1", tools: [picked])
        let off = caller.params(of: rulesSet).last.flatMap { $0 }?["tools"]?.arrayValue?.first
        XCTAssertEqual(off?["choice"]?.stringValue, "off")
        XCTAssertNil(off?["reviewedHash"])
    }

    func testARefusedSaveSaysWhyAndAChangedToolIsNamedAsChanged() async throws {
        for (refusal, expected) in [
            (GatewayProductivityError.changed, ProductivityError.changed),
            (.staleRevision(current: 9), .staleVersion),
            (.needsReason, .refused(GatewayProductivityError.needsReason.message)),
        ] {
            let caller = serversRead()
            caller.on(rulesSet) { _ in throw refusal }
            let service = makeService(caller)
            var picked = try await readMail(service)
            picked.rule = .asks
            await assertFails({ $0 == expected }) {
                try await service.saveRules(serverId: "srv1", tools: [picked])
            }
        }
    }

    func testAConnectionThatChangedSavesNothing() async throws {
        let caller = serversRead()
        var current = true
        let service = makeService(caller, isCurrent: { current })
        var picked = try await readMail(service)
        picked.rule = .asks
        current = false // the person selected another server with this screen still open
        await assertFails({ if case .refused = $0 { return true } else { return false } }) {
            try await service.saveRules(serverId: "srv1", tools: [picked])
        }
        await assertFails({ if case .refused = $0 { return true } else { return false } }) {
            _ = try await service.setDefault(serverId: "srv1", enabled: true)
        }
        XCTAssertFalse(caller.methods.contains(rulesSet))
        XCTAssertFalse(caller.methods.contains("_acpcode/mcp/servers/setDefault"))
    }

    func testAnActRefusalForAnIrreversibleToolNamesTheFix() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/act") { _ in
            throw GatewayProductivityError.rpc(code: -32001, message: "irreversible", reason: "irreversible")
        }
        let text = "Set the tool to Allow in Tools to use it."
        await assertFails({ $0 == .refused(text) }) {
            _ = try await makeService(caller).addTask(title: "Call", clientId: UUID())
        }
        XCTAssertFalse(productivityCanRetrySameId(ProductivityError.refused(text)))
    }

    func testSavingAServerTheOwnerHasNotReadSendsNothing() async {
        let caller = serversRead()
        await assertFails({ $0 == .staleVersion }) {
            try await makeService(caller).saveRules(serverId: "unknown", tools: [ProdTool(name: "read_mail", title: "Read", rule: .runs, canAllow: true)])
        }
        XCTAssertTrue(caller.params(of: "_acpcode/mcp/rules/set").isEmpty)
    }

    // MARK: Session start

    func testStartSessionUsesTheWorkspaceFolderAndTheShellRunnerOnlyWhenAsked() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/info") { _ in
            .object([
                "workspace": .object(["projectId": .string("w1"), "path": .string("/Users/x/Workspace")]),
                "runner": .string("omp"), "shellRunner": .string("omp-shell"), "timezone": .string("Europe/London"),
                "workingHours": .array([.string("09:00"), .string("18:00")]),
                "counts": .object(["approvals": .int(0), "openTasks": .int(0), "failedRoutines": .int(0)]),
            ])
        }
        var requests: [GatewayProductivityService.StartRequest] = []
        let service = makeService(caller, start: { request in requests.append(request); return "session-7" })

        let plain = try await service.startSession(serverIds: ["m1"], shell: false)
        let shell = try await service.startSession(serverIds: ["m1"], shell: true)
        XCTAssertEqual(plain, "session-7")
        XCTAssertEqual(requests.map(\.cwd), ["/Users/x/Workspace", "/Users/x/Workspace"])
        XCTAssertEqual(requests.map(\.runner), ["omp", "omp-shell"])
        XCTAssertEqual(requests.first?.mcpIDs, ["m1"])
    }

    func testTheShellSwitchAndTheChosenAgentMustAgree() throws {
        func pick(_ chosen: String?, _ shell: Bool, shellRunner: String = "omp-shell") throws -> String {
            try GatewayProductivityService.runner(chosen: chosen, shell: shell, standard: "omp", shellRunner: shellRunner)
        }
        XCTAssertEqual(try pick(nil, false), "omp")
        XCTAssertEqual(try pick("claude", false), "claude")
        XCTAssertEqual(try pick("omp", true), "omp-shell", "the switch is not lost because an agent is named")
        XCTAssertThrowsError(try pick("omp-shell", false), "no shell without the confirmed switch")
        XCTAssertThrowsError(try pick("claude", true))
        XCTAssertThrowsError(try pick("omp", true, shellRunner: ""))
    }

    func testStartSessionWithoutTheGatewayIsOffline() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/info") { _ in throw GatewayProductivityError.disconnected }
        await assertFails({ $0 == .offline }) {
            _ = try await makeService(caller).startSession(serverIds: [], shell: false)
        }
    }

    // MARK: Not built yet

    func testTodayAndRoutinesAreUnavailableNotEmpty() async {
        let service = makeService(FakeWorkspaceCaller())
        await assertFails({ $0 == .unavailable }) { _ = try await service.today() }
        await assertFails({ $0 == .unavailable }) { _ = try await service.routines() }
        await assertFails({ $0 == .unavailable }) { _ = try await service.addTask(title: "x", clientId: UUID()) }
    }
}

/// The Productivity approvals screen also shows the calls a live session is holding, and says it is offline when the
/// connection itself fails.
@MainActor
final class ProductivityHeldApprovalTests: XCTestCase {

    func testOnlyWorkspaceApprovalsAreShown() {
        let projects = [
            GatewayProject(id: "code", name: "app", path: "/p/app"),
            GatewayProject(id: "work", name: "Productivity", path: "/p/work", kind: "productivity"),
        ]
        let held = ["code", "work", "gone"].map {
            GatewayApproval(approvalId: "a-\($0)", sessionId: "s", projectId: $0, toolCall: .object([:]),
                            options: [], since: "2026-12-24T00:00:00Z")
        }
        XCTAssertEqual(ApprovalsInboxView.workspaceApprovals(held, projects: projects).map(\.approvalId), ["a-work"])
    }

    func testAConnectionFailureReadsAsOffline() async {
        struct SocketClosed: Error {}
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/proposals/list") { _ in throw SocketClosed() }
        let service = GatewayProductivityService(workspace: GatewayWorkspace(caller), isCurrent: { true },
                                                 startSession: { _ in "s" })
        do {
            _ = try await service.pendingProposals()
            XCTFail("expected an error")
        } catch {
            XCTAssertEqual((error as? ProductivityError)?.message, ProductivityError.offline.message)
        }
    }
}
