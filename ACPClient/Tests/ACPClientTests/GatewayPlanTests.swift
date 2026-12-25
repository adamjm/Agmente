import XCTest
import ACP
@testable import ACPClient

/// Records each call and answers from a table, or throws the error it was given.
private final class PlanFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]
    var error: Error?

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        if let error { throw error }
        return results[method] ?? .null
    }
}

private func planRefusal(_ code: Int, _ message: String, data: [String: ACP.Value]) -> ACPServiceError {
    let error = ACPError.serverError(code: code, message: message)
    return ACPServiceError.rpcData(id: .number(1), error: error, data: .object(data))
}

final class GatewayPlanTests: XCTestCase {
    func testPlanSendsServerAndItemAndReadsTheSessionId() async throws {
        let fake = PlanFakeGateway()
        fake.results["_acpcode/productivity/plan"] = .object(["sessionId": .string("s-plan-1")])
        let id = try await GatewayWorkspace(fake).planTask(serverId: "0123456789abcdef0123456789abcdef", itemId: "t1")
        XCTAssertEqual(id, "s-plan-1")
        XCTAssertEqual(fake.calls.first?.method, "_acpcode/productivity/plan")
        XCTAssertEqual(fake.calls.first?.params?["serverId"]?.stringValue, "0123456789abcdef0123456789abcdef")
        XCTAssertEqual(fake.calls.first?.params?["itemId"]?.stringValue, "t1")
    }

    func testTooSoonIsItsOwnCase() async {
        let fake = PlanFakeGateway()
        fake.error = planRefusal(-32001, "planning was asked for too recently", data: ["reason": .string("too_soon")])
        do {
            _ = try await GatewayWorkspace(fake).planTask(serverId: "s", itemId: "t1")
            XCTFail("expected a refusal")
        } catch let error as GatewayProductivityError {
            XCTAssertEqual(error, .tooSoon)
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    func testPromptNotSentKeepsTheSessionToOpen() async {
        let fake = PlanFakeGateway()
        fake.error = planRefusal(-32015, "the session was made, but the prompt was not accepted",
                                 data: ["sessionId": .string("s9"), "promptSent": .bool(false)])
        do {
            _ = try await GatewayWorkspace(fake).planTask(serverId: "s", itemId: "t1")
            XCTFail("expected a refusal")
        } catch let error as GatewayProductivityError {
            XCTAssertEqual(error, .promptNotSent(sessionId: "s9"))
        } catch {
            XCTFail("unexpected \(error)")
        }
    }

    func testPromptNotSentWithoutASessionIdStaysAPlainRefusal() {
        let error = GatewayProductivityError.from(code: -32015, message: "x", data: nil)
        XCTAssertEqual(error, .rpc(code: -32015, message: "x", reason: nil))
    }

    /// A missing-preparation note on a task reaches the client as its own field, marked as the assistant's, and
    /// the worth-planning list is kept as the gateway sent it.
    func testMissingPreparationNoteAndWorthPlanningDecode() async throws {
        let fake = PlanFakeGateway()
        let note: ACP.Value = .object([
            "text": .string("Needs a call time"), "by": .string("assistant"), "runId": .string("r1"),
            "created": .string("2026-12-25T07:00:00Z"),
        ])
        fake.results["_acpcode/productivity/upcoming"] = .object([
            "from": .string("2026-12-26"), "to": .string("2026-12-26"), "timezone": .string("UTC"),
            "configured": .bool(true), "sources": .array([]),
            "days": .array([.object([
                "date": .string("2026-12-26"), "events": .array([]),
                "due": .array([.object([
                    "serverId": .string("s"), "id": .string("t1"), "title": .string("Vendor call"),
                    "dueAllDay": .bool(true), "done": .bool(false), "canComplete": .bool(false),
                    "flags": .array([.string("missing_preparation")]), "missingPreparation": note,
                ])]),
                "routines": .array([]), "proposed": .array([]), "flags": .array([]),
            ])]),
            "worthPlanning": .array([.object([
                "kind": .string("task"), "serverId": .string("s"), "itemId": .string("t1"),
                "title": .string("Vendor call"), "reason": .string("missing_preparation"), "assistantNote": note,
            ])]),
        ])
        let answer = try await GatewayWorkspace(fake).agendaUpcoming()
        let task = try XCTUnwrap(answer.days.first?.due.first)
        XCTAssertEqual(task.missingPreparation?.text, "Needs a call time")
        XCTAssertEqual(task.missingPreparation?.runId, "r1")
        XCTAssertEqual(task.flags, ["missing_preparation"])
        XCTAssertEqual(answer.worthPlanning.count, 1)
        XCTAssertEqual(answer.worthPlanning.first?.reason, .missingPreparation)
        XCTAssertEqual(answer.worthPlanning.first?.assistantNote?.text, "Needs a call time")
    }

    func testMissingPreparationFromAnotherOriginIsDropped() {
        let value: ACP.Value = .object(["text": .string("x"), "by": .string("mail")])
        XCTAssertNil(GatewayAssistantNote(gatewayValue: value))
    }
}
