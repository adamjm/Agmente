import XCTest
import ACP
@testable import ACPClient

/// Records each call and answers from a table (simplify-build-plan 6): the source propose, clear and set calls, the
/// task undo, and the `sources` member of `productivity/info`.
private final class SourcesFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        return results[method] ?? .null
    }
}

/// Signs with nothing: it keeps the message, so a test can read exactly what would be signed.
private final class RecordingSigner: GatewayDeviceSigning, @unchecked Sendable {
    var messages: [Data] = []

    func sign(_ message: Data) async throws -> Data {
        messages.append(message)
        return Data([1, 2, 3])
    }
}

final class GatewayAgendaSourcesTests: XCTestCase {
    private let serverId = String(repeating: "a", count: 32)
    private let gatewayId = String(repeating: "b", count: 32)
    private let device = "phone-1"
    private let nonce = String(repeating: "c", count: 32)

    /// A mapping text with characters that a re-encoding would change: spaces, escaped quotes and a non-ASCII letter.
    private let mappingText = "{\"fields\": {\"title\":  \"subject\", \"due\": \"dué\"}, \"quote\": \"\\\"x\\\"\"}"

    private func proposalValue(needsAllow: Bool = false) -> ACP.Value {
        .object([
            "tool": .string("list_tasks"),
            "needsAllow": .bool(needsAllow),
            "mapping": .string(mappingText),
            "mappingHash": .string(GatewayDeviceSignature.contentHash(mappingText)),
            "sample": .array((1...7).map { .object(["title": .string("Task \($0)"), "due": .string("2026-12-30")]) }),
            "problems": .array([.string("No due date found.")]),
            "writes": .object(["task_add": .bool(true), "task_done": .bool(false)]),
        ])
    }

    func testProposeSendsTheServerKindAndAnOptionalTool() async throws {
        let fake = SourcesFakeGateway()
        fake.results["_acpcode/productivity/source/propose"] = proposalValue()
        let workspace = GatewayWorkspace(fake)
        _ = try await workspace.proposeSource(serverId: serverId, kind: .tasks)
        _ = try await workspace.proposeSource(serverId: serverId, kind: .events, tool: "calendar_read")

        XCTAssertEqual(fake.calls[0].method, "_acpcode/productivity/source/propose")
        XCTAssertEqual(fake.calls[0].params?["serverId"]?.stringValue, serverId)
        XCTAssertEqual(fake.calls[0].params?["kind"]?.stringValue, "tasks")
        XCTAssertNil(fake.calls[0].params?["tool"], "no tool is sent when the gateway should choose one")
        XCTAssertEqual(fake.calls[1].params?["kind"]?.stringValue, "events")
        XCTAssertEqual(fake.calls[1].params?["tool"]?.stringValue, "calendar_read")
    }

    func testProposeDecodesEveryFieldAndKeepsFiveSampleRows() async throws {
        let fake = SourcesFakeGateway()
        fake.results["_acpcode/productivity/source/propose"] = proposalValue()
        let proposal = try await GatewayWorkspace(fake).proposeSource(serverId: serverId, kind: .tasks)

        XCTAssertEqual(proposal.tool, "list_tasks")
        XCTAssertFalse(proposal.needsAllow)
        XCTAssertEqual(proposal.mappingText, mappingText)
        XCTAssertEqual(proposal.mappingHash, GatewayDeviceSignature.contentHash(mappingText))
        XCTAssertEqual(proposal.sample.count, 5, "the sample is capped at five rows")
        XCTAssertEqual(proposal.sample.first, GatewaySourceSample(title: "Task 1", start: nil, due: "2026-12-30"))
        XCTAssertEqual(proposal.problems, ["No due date found."])
        XCTAssertTrue(proposal.writesTaskAdd)
        XCTAssertFalse(proposal.writesTaskDone)
    }

    func testAToolThatNeedsAllowNeedsNoMapping() async throws {
        let fake = SourcesFakeGateway()
        fake.results["_acpcode/productivity/source/propose"] = .object([
            "tool": .string("list_tasks"), "needsAllow": .bool(true),
        ])
        let proposal = try await GatewayWorkspace(fake).proposeSource(serverId: serverId, kind: .tasks)
        XCTAssertTrue(proposal.needsAllow)
        XCTAssertEqual(proposal.sample, [])
        XCTAssertEqual(proposal.mappingText, "")
    }

    func testAProposalThatIsNotAllowedAndHasNoMappingIsAnInvalidAnswer() async {
        let fake = SourcesFakeGateway()
        fake.results["_acpcode/productivity/source/propose"] = .object(["tool": .string("list_tasks")])
        do {
            _ = try await GatewayWorkspace(fake).proposeSource(serverId: serverId, kind: .tasks)
            XCTFail("a proposal with no mapping must not be read as usable")
        } catch GatewayProductivityError.invalidResponse(let what) {
            XCTAssertEqual(what, "mapping")
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    func testClearNeedsOnlyTheServerAndKind() async throws {
        let fake = SourcesFakeGateway()
        try await GatewayWorkspace(fake).clearSource(serverId: serverId, kind: .events)
        XCTAssertEqual(fake.calls.map(\.method), ["_acpcode/productivity/source/clear"])
        XCTAssertEqual(fake.calls[0].params, .object(["serverId": .string(serverId), "kind": .string("events")]))
    }

    func testUndoSendsTaskUndoForTheOwnListAndDecodesTheTask() async throws {
        let fake = SourcesFakeGateway()
        fake.results["_acpcode/productivity/act"] = .object([
            "item": .object(["serverId": .string("gateway"), "id": .string("t9"), "title": .string("Pay"),
                             "done": .bool(false), "canComplete": .bool(true), "flags": .array([])]),
        ])
        let task = try await GatewayWorkspace(fake).undoTask(serverId: "gateway", itemId: "t9")
        XCTAssertEqual(task.id, "t9")
        XCTAssertFalse(task.done)
        XCTAssertEqual(fake.calls[0].params, .object([
            "action": .string("task_undo"), "serverId": .string("gateway"), "itemId": .string("t9"),
        ]))
    }

    func testSetSendsTheExactMappingTextAndSignsItWithServerAndKind() async throws {
        let fake = SourcesFakeGateway()
        let signer = RecordingSigner()
        let proposal = try GatewaySourceProposal(gatewayValue: proposalValue())
        try await GatewayClient(fake).setSource(serverId: serverId, kind: .tasks, proposal: proposal,
                                                gatewayID: gatewayId, device: device, nonce: nonce,
                                                now: Date(timeIntervalSince1970: 1_000), signer: signer)

        XCTAssertEqual(fake.calls.map(\.method), ["_acpcode/productivity/source/set"])
        let params = try XCTUnwrap(fake.calls[0].params)
        XCTAssertEqual(params["kind"]?.stringValue, "tasks")
        XCTAssertEqual(params["serverId"]?.stringValue, serverId)
        XCTAssertEqual(params["mapping"]?.stringValue, mappingText, "the mapping is sent as the exact text")

        let message = try XCTUnwrap(signer.messages.first.flatMap { String(data: $0, encoding: .utf8) })
        let fields = message.components(separatedBy: "\n")
        XCTAssertEqual(fields.count, 7)
        XCTAssertEqual(fields[1], gatewayId)
        XCTAssertEqual(fields[2], "source_set", "the signed action is source_set")
        XCTAssertEqual(fields[3], GatewayDeviceSignature.contentHash("\(serverId)\ntasks\n\(mappingText)"),
                       "the signature covers the server, the kind and the mapping's bytes, so it fits no other")
        XCTAssertEqual(fields[4], device)
        XCTAssertEqual(fields[5], nonce)
        XCTAssertEqual(fields[6], "1120", "the approval expires a fixed lifetime after now")
        XCTAssertEqual(params["signature"]?["sig"]?.stringValue, Data([1, 2, 3]).base64EncodedString())
    }

    /// The wire shapes as literal JSON (simplify-build-plan 6, "Shapes, exactly"). The content hash is a fixed value:
    /// SHA-256 of "aaaa...a\nevents\n{\"events\":{}}".
    func testTheSignedContentOfASetIsServerKindAndMappingOnTheirOwnLines() async throws {
        let fake = SourcesFakeGateway()
        fake.results["_acpcode/productivity/source/propose"] = try literal(#"""
        {"tool":"list_events","needsAllow":false,"mapping":"{\"events\":{}}",
         "mappingHash":"c92eb6614a5faa1fb6a92b73975849df6fd21a7efa331486f744ed373b64723e",
         "sample":[{"title":"Stand-up","start":"2026-12-28T09:00:00+11:00"}],"problems":[],
         "writes":{"task_add":false,"task_done":false}}
        """#)
        fake.results["_acpcode/productivity/source/set"] = try literal(#"{"sources":{"tasks":null,"events":"s"}}"#)
        let signer = RecordingSigner()
        let proposal = try await GatewayWorkspace(fake).proposeSource(serverId: serverId, kind: .events)
        XCTAssertEqual(proposal.sample, [GatewaySourceSample(title: "Stand-up", start: "2026-12-28T09:00:00+11:00", due: nil)])
        try await GatewayClient(fake).setSource(serverId: serverId, kind: .events, proposal: proposal,
                                                gatewayID: gatewayId, device: device, nonce: nonce,
                                                now: Date(timeIntervalSince1970: 1_000), signer: signer)

        let message = try XCTUnwrap(signer.messages.first.flatMap { String(data: $0, encoding: .utf8) })
        XCTAssertEqual(message.components(separatedBy: "\n")[3],
                       "f77b6d15e754befd84780d9bfa512a895805f929f6a571baa60647e7bf10ae06")
        let params = try XCTUnwrap(fake.calls.last?.params)
        XCTAssertEqual(params["serverId"]?.stringValue, serverId)
        XCTAssertEqual(params["kind"]?.stringValue, "events")
        XCTAssertEqual(params["mapping"]?.stringValue, #"{"events":{}}"#)
        XCTAssertEqual(Set(params.objectValue?.keys.map { $0 } ?? []), ["serverId", "kind", "mapping", "signature"])
    }

    func testInfoSourcesAndAToolThatNeedsAllowFromLiteralJSON() async throws {
        let fake = SourcesFakeGateway()
        fake.results["_acpcode/productivity/info"] = try literal(#"""
        {"workspace":{"projectId":"p1","path":"/w"},"counts":{"approvals":0,"openTasks":0,"failedRoutines":0},
         "sources":{"tasks":"gw1","events":null}}
        """#)
        fake.results["_acpcode/productivity/source/propose"] = try literal(#"""
        {"tool":"list_tasks","needsAllow":true,"problems":[],"sample":[],"writes":{}}
        """#)
        let workspace = GatewayWorkspace(fake)
        let info = try await workspace.info()
        XCTAssertEqual(info.sources, GatewayAgendaSources(tasksServerId: "gw1", eventsServerId: nil))
        let proposal = try await workspace.proposeSource(serverId: serverId, kind: .tasks)
        XCTAssertTrue(proposal.needsAllow)
        XCTAssertFalse(proposal.writesTaskAdd)
    }

    private func literal(_ json: String) throws -> ACP.Value {
        try JSONDecoder().decode(ACP.Value.self, from: Data(json.utf8))
    }

    func testSetRefusesAProposalWhoseHashNoLongerMatchesItsTextBeforeAnyCall() async throws {
        let fake = SourcesFakeGateway()
        let signer = RecordingSigner()
        var value = proposalValue()
        value = value.withField("mappingHash", .string(String(repeating: "0", count: 64)))
        let proposal = try GatewaySourceProposal(gatewayValue: value)
        do {
            try await GatewayClient(fake).setSource(serverId: serverId, kind: .tasks, proposal: proposal,
                                                    gatewayID: gatewayId, device: device, nonce: nonce,
                                                    now: Date(timeIntervalSince1970: 1_000), signer: signer)
            XCTFail("a mismatched hash must not be signed")
        } catch GatewayMCPAdminError.refused(_, _, let reason) {
            XCTAssertEqual(reason, "changed")
        } catch {
            XCTFail("unexpected \(error)")
        }
        XCTAssertTrue(fake.calls.isEmpty)
        XCTAssertTrue(signer.messages.isEmpty)
    }

    func testInfoReadsTheSourcesAndAnOlderGatewayHasNone() async throws {
        let fake = SourcesFakeGateway()
        let base: [String: ACP.Value] = [
            "workspace": .object(["projectId": .string("p1"), "path": .string("/w")]),
            "counts": .object(["approvals": .int(0), "openTasks": .int(0), "failedRoutines": .int(0)]),
        ]
        fake.results["_acpcode/productivity/info"] = .object(base.merging([
            "sources": .object(["tasks": .null, "events": .string(serverId)]),
        ]) { $1 })
        let info = try await GatewayWorkspace(fake).info()
        XCTAssertEqual(info.sources, GatewayAgendaSources(tasksServerId: nil, eventsServerId: serverId))

        fake.results["_acpcode/productivity/info"] = .object(base)
        let older = try await GatewayWorkspace(fake).info()
        XCTAssertNil(older.sources, "a gateway without sources keeps the screens as they were")
    }
}

private extension ACP.Value {
    /// A copy of an object with one member replaced. Only for building test answers.
    func withField(_ key: String, _ value: ACP.Value) -> ACP.Value {
        guard case .object(var object) = self else { return self }
        object[key] = value
        return .object(object)
    }
}
