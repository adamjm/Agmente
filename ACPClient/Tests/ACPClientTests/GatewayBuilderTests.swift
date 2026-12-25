import XCTest
import ACP
@testable import ACPClient

/// Records each call and answers from a table, or throws the error it was given.
private final class BuilderFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]
    var error: Error?

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        if let error { throw error }
        return results[method] ?? .null
    }
}

private func refusal(_ reason: String) -> ACPServiceError {
    let error = ACPError.serverError(code: -32001, message: "refused")
    return ACPServiceError.rpcData(id: .number(1), error: error, data: .object(["reason": .string(reason)]))
}

final class GatewayBuilderTests: XCTestCase {
    func testPrepareSendsGoalAndReadsPrompt() async throws {
        let fake = BuilderFakeGateway()
        fake.results["_acpcode/builder/prepare"] = .object([
            "projectId": .string("p1"), "path": .string("/roots/acpcode-agents"),
            "slug": .string("mail-helper"), "prompt": .string("First message"),
        ])
        let prepared = try await GatewayClient(fake).builderPrepare(goal: "Sort my mail", name: "Mail helper")
        XCTAssertEqual(prepared, GatewayAgentPrepared(projectId: "p1", path: "/roots/acpcode-agents", slug: "mail-helper", prompt: "First message"))
        XCTAssertEqual(fake.calls.first?.params?["goal"]?.stringValue, "Sort my mail")
        XCTAssertEqual(fake.calls.first?.params?["name"]?.stringValue, "Mail helper")
        XCTAssertNil(fake.calls.first?.params?["routineId"])
    }

    func testListReadsProblemCountAndState() async throws {
        let fake = BuilderFakeGateway()
        fake.results["_acpcode/builder/list"] = .object(["agents": .array([
            .object(["slug": .string("a"), "name": .string("A"), "problemCount": .int(2)]),
            .object(["slug": .string("b"), "name": .string("B"), "problemCount": .int(0), "importedVersion": .int(3), "routineId": .string("r1")]),
            .object(["slug": .string("c"), "name": .string("C"), "problemCount": .int(0)]),
        ])])
        let rows = try await GatewayClient(fake).builderList()
        XCTAssertEqual(rows.map { $0.stateText() }, ["2 problems", "Imported as version 3", "Ready to import"])
        XCTAssertEqual(rows[1].routineId, "r1")
        XCTAssertEqual(rows[1].stateText(changedSinceImport: true), "Changed since import")
    }

    func testCheckReadsFilesToolsAndChanges() async throws {
        let fake = BuilderFakeGateway()
        fake.results["_acpcode/builder/check"] = .object([
            "slug": .string("a"), "hash": .string(String(repeating: "a", count: 64)), "name": .string("A"),
            "description": .string("d"),
            "schedule": .object(["days": .array([.int(1)]), "times": .array([.string("09:00")])]),
            "servers": .array([.object(["name": .string("mail"), "id": .string("0123"), "found": .bool(true)])]),
            "files": .array([.object(["path": .string("agent.md"), "bytes": .int(5), "content": .string("hello")])]),
            "tools": .array([.object(["name": .string("t"), "command": .string("node"), "entry": .string("server.mjs"), "allowedDomains": .array([])])]),
            "problems": .array([]),
            "changes": .object(["added": .array([.string("x")]), "removed": .array([]), "changed": .array([])]),
        ])
        let check = try await GatewayClient(fake).builderCheck(slug: "a")
        XCTAssertEqual(check.files.first?.content, "hello")
        XCTAssertEqual(check.tools.first?.entry, "server.mjs")
        XCTAssertTrue(check.needsSignature)
        XCTAssertEqual(check.changes?.added, ["x"])
        XCTAssertEqual(check.servers.first?.found, true)
        XCTAssertEqual(GatewayScheduleWords.describe(check.schedule), "Mon at 09:00")
    }

    func testImportSendsSignatureAndKeepsRefusalReason() async throws {
        let fake = BuilderFakeGateway()
        fake.results["_acpcode/builder/import"] = .object(["slug": .string("a"), "routineId": .string("r1"), "version": .int(1), "hash": .string("h")])
        let sig = GatewayDeviceApproval(nonce: "n", expires: 100, sig: "AAAA")
        let done = try await GatewayClient(fake).builderImport(slug: "a", hash: "h", signature: sig)
        XCTAssertEqual(done.version, 1)
        let sent = fake.calls.last?.params?["signature"]
        XCTAssertEqual(sent?["nonce"]?.stringValue, "n")
        XCTAssertEqual(sent?["expires"]?.intValue, 100)

        fake.error = refusal("changed")
        do {
            _ = try await GatewayClient(fake).builderImport(slug: "a", hash: "h", signature: nil)
            XCTFail("expected a refusal")
        } catch let error as GatewayBuilderError {
            XCTAssertEqual(error.reason, "changed")
        }
    }

    func testRunnerDecodesIsolationAndProductivity() throws {
        let full = try ACP.Value.object(["id": .string("bob"), "name": .string("Bob"), "isolation": .string("sandbox"), "productivity": .bool(true)]).decoded(as: GatewayRunner.self)
        XCTAssertEqual(full.isolation, "sandbox")
        XCTAssertTrue(full.productivity)
        let bare = try ACP.Value.object(["id": .string("x"), "name": .string("X")]).decoded(as: GatewayRunner.self)
        XCTAssertNil(bare.isolation)
        XCTAssertFalse(bare.productivity)
    }
}
