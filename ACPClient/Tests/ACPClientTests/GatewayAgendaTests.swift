import XCTest
import ACP
@testable import ACPClient

/// Records each call and answers from a table, or throws the error it was given.
private final class AgendaFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var results: [String: ACP.Value] = [:]
    var error: Error?

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        if let error { throw error }
        return results[method] ?? .null
    }
}

private func agendaRefusal(_ code: Int, _ message: String, reason: String? = nil) -> ACPServiceError {
    var data: [String: ACP.Value] = [:]
    if let reason { data["reason"] = .string(reason) }
    let error = ACPError.serverError(code: code, message: message)
    return ACPServiceError.rpcData(id: .number(1), error: error, data: .object(data))
}

private let sampleSource: ACP.Value = .object([
    "serverId": .string("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
    "name": .string("Calendar"),
    "kind": .string("events"),
    "ok": .bool(true),
    "fetchedAt": .string("2026-12-24T08:00:00+00:00"),
    "truncated": .bool(false),
])

private let sampleEvent: ACP.Value = .object([
    "serverId": .string("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
    "id": .string("ev1"),
    "title": .string("Dentist"),
    "start": .string("2026-12-24T09:00:00+00:00"),
    "end": .string("2026-12-24T09:30:00+00:00"),
    "allDay": .bool(false),
    "location": .string("High Street"),
    "people": .array([.string("Sam")]),
    "flags": .array([.string("early")]),
    "unknownField": .int(7),
])

private let sampleTask: ACP.Value = .object([
    "serverId": .string("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"),
    "id": .string("t1"),
    "title": .string("Send invoice"),
    "due": .string("2026-12-24"),
    "dueAllDay": .bool(true),
    "note": .string("Quarter two"),
    "done": .bool(false),
    "canComplete": .bool(true),
    "flags": .array([]),
])

private let sampleProposal: ACP.Value = .object([
    "id": .string("p1"), "state": .string("pending"), "tool": .string("send_mail"),
    "revision": .int(3), "argsHash": .string("abc"), "summary": .string("Reply"),
    "rehearsal": .bool(false), "created": .string("2026-12-24T07:00:00Z"),
    "expires": .string("2026-12-25T07:00:00Z"),
])

/// A complete, minimal answer for each read, so a test can remove one member at a time.
private let completeAnswers: [String: [String: ACP.Value]] = [
    "today": [
        "date": .string("d"), "configured": .bool(true), "sources": .array([]), "proposals": .array([]),
        "events": .array([]), "tasks": .array([]),
    ],
    "upcoming": [
        "from": .string("a"), "to": .string("b"), "configured": .bool(true), "sources": .array([]),
        "days": .array([]),
    ],
    "tasks": [
        "openCount": .int(0), "configured": .bool(true), "sources": .array([]), "sections": .array([]),
        "proposals": .array([]),
    ],
    "refresh": ["checkedAt": .string("c"), "sources": .array([])],
]

final class GatewayAgendaTests: XCTestCase {

    private func read(_ name: String, _ service: GatewayWorkspace) async throws {
        switch name {
        case "today": _ = try await service.agendaToday()
        case "upcoming": _ = try await service.agendaUpcoming()
        case "tasks": _ = try await service.agendaTasks()
        default: _ = try await service.agendaRefresh()
        }
    }

    /// A missing list must not read as empty: that would hide a failed source or a waiting approval.
    func testEveryRequiredMemberIsRequired() async throws {
        for (name, answer) in completeAnswers {
            let fake = AgendaFakeGateway()
            fake.results["_acpcode/productivity/\(name)"] = .object(answer)
            try await read(name, GatewayWorkspace(fake))
            for key in answer.keys {
                var cut = answer
                cut[key] = nil
                fake.results["_acpcode/productivity/\(name)"] = .object(cut)
                do {
                    try await read(name, GatewayWorkspace(fake))
                    XCTFail("\(name) without \(key) decoded")
                } catch GatewayProductivityError.invalidResponse {
                } catch {
                    XCTFail("unexpected error \(error)")
                }
            }
        }
    }

    func testEventWithoutEndIsAnInvalidResponse() async {
        let fake = AgendaFakeGateway()
        var answer = completeAnswers["today"]!
        answer["events"] = .array([.object([
            "serverId": .string("s"), "id": .string("e"), "title": .string("Lunch"), "start": .string("2026-12-24"),
        ])])
        fake.results["_acpcode/productivity/today"] = .object(answer)
        do {
            _ = try await GatewayWorkspace(fake).agendaToday()
            XCTFail("expected invalidResponse")
        } catch GatewayProductivityError.invalidResponse(let what) {
            XCTAssertEqual(what, "event")
        } catch {
            XCTFail("unexpected error \(error)")
        }
    }

    /// The members the other tests leave out: a failed source, and an event's and task's optional text.
    func testOptionalMembersAreKept() async throws {
        let fake = AgendaFakeGateway()
        var answer = completeAnswers["today"]!
        answer["sources"] = .array([.object([
            "serverId": .string("s"), "name": .string("Todo"), "kind": .string("tasks"), "ok": .bool(false),
            "errorCode": .string("timeout"), "truncated": .bool(true),
        ])])
        answer["events"] = .array([.object([
            "serverId": .string("se"), "id": .string("e"), "title": .string("Call"), "start": .string("a"),
            "end": .string("b"), "video": .string("https://example.com/v"),
        ])])
        answer["tasks"] = .array([.object([
            "serverId": .string("st"), "id": .string("t"), "title": .string("Pay"), "note": .string("the note"),
            "origin": .string("the origin"), "flags": .array([.string("no_time")]),
        ])])
        fake.results["_acpcode/productivity/today"] = .object(answer)
        let today = try await GatewayWorkspace(fake).agendaToday()
        XCTAssertEqual(today.sources, [GatewayAgendaSource(
            serverId: "s", name: "Todo", kind: "tasks", ok: false, errorCode: "timeout", fetchedAt: nil, truncated: true)])
        XCTAssertEqual(today.events[0].serverId, "se")
        XCTAssertEqual(today.events[0].video, "https://example.com/v")
        XCTAssertEqual(today.tasks[0].serverId, "st")
        XCTAssertEqual(today.tasks[0].note, "the note")
        XCTAssertEqual(today.tasks[0].origin, "the origin")
        XCTAssertNil(today.tasks[0].due)
        XCTAssertEqual(today.tasks[0].flags, ["no_time"])
    }

    // MARK: - today

    func testTodayDecodesEventsTasksSourcesAndProposals() async throws {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/today"] = .object([
            "date": .string("2026-12-24"),
            "timezone": .string("Europe/London"),
            "configured": .bool(true),
            "canAddTask": .bool(true),
            "checkedAt": .string("2026-12-24T08:00:00+00:00"),
            "sources": .array([sampleSource]),
            "proposals": .array([sampleProposal]),
            "events": .array([sampleEvent]),
            "tasks": .array([sampleTask]),
            "notes": .array([]),
            "somethingNew": .bool(true),
        ])
        let today = try await GatewayWorkspace(fake).agendaToday()
        XCTAssertEqual(fake.calls.map(\.method), ["_acpcode/productivity/today"])
        XCTAssertEqual(today.date, "2026-12-24")
        XCTAssertEqual(today.timezone, "Europe/London")
        XCTAssertTrue(today.configured)
        XCTAssertTrue(today.canAddTask)
        XCTAssertEqual(today.checkedAt, "2026-12-24T08:00:00+00:00")

        XCTAssertEqual(today.sources.count, 1)
        XCTAssertEqual(today.sources[0].name, "Calendar")
        XCTAssertEqual(today.sources[0].kind, "events")
        XCTAssertTrue(today.sources[0].ok)
        XCTAssertNil(today.sources[0].errorCode)

        XCTAssertEqual(today.events.count, 1)
        let event = today.events[0]
        XCTAssertEqual(event.id, "ev1")
        XCTAssertEqual(event.title, "Dentist")
        XCTAssertEqual(event.start, "2026-12-24T09:00:00+00:00")
        XCTAssertEqual(event.end, "2026-12-24T09:30:00+00:00")
        XCTAssertFalse(event.allDay)
        XCTAssertEqual(event.location, "High Street")
        XCTAssertEqual(event.people, ["Sam"])
        XCTAssertNil(event.video)
        XCTAssertEqual(event.flags, ["early"])

        XCTAssertEqual(today.tasks.count, 1)
        XCTAssertEqual(today.tasks[0].due, "2026-12-24")
        XCTAssertTrue(today.tasks[0].dueAllDay)
        XCTAssertFalse(today.tasks[0].done)
        XCTAssertNil(today.tasks[0].doneAt)
        XCTAssertTrue(today.tasks[0].canComplete)

        XCTAssertEqual(today.proposals.count, 1)
        XCTAssertTrue(today.proposals[0].canApprove)
        XCTAssertEqual(today.proposals[0].argsHash, "abc")
        XCTAssertTrue(today.notes.isEmpty)
    }

    func testTodayWithOptionalFieldsAbsentStillDecodes() async throws {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/today"] = .object([
            "date": .string("2026-12-24"),
            "configured": .bool(false),
            "sources": .array([]),
            "proposals": .array([]),
            "events": .array([.object([
                "serverId": .string("s"), "id": .string("e"), "title": .string("Lunch"),
                "start": .string("2026-12-24"), "end": .string("2026-12-25"), "allDay": .bool(true),
            ])]),
            "tasks": .array([]),
        ])
        let today = try await GatewayWorkspace(fake).agendaToday()
        XCTAssertFalse(today.configured)
        XCTAssertNil(today.checkedAt)
        XCTAssertTrue(today.sources.isEmpty)
        XCTAssertTrue(today.proposals.isEmpty)
        let event = today.events[0]
        XCTAssertEqual(event.end, "2026-12-25")
        XCTAssertTrue(event.allDay)
        XCTAssertNil(event.location)
        XCTAssertTrue(event.people.isEmpty)
        XCTAssertTrue(event.flags.isEmpty)
    }

    func testTodayMissingEventsIsAnInvalidResponse() async {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/today"] = .object([
            "date": .string("2026-12-24"),
            "tasks": .array([]),
        ])
        do {
            _ = try await GatewayWorkspace(fake).agendaToday()
            XCTFail("expected invalidResponse")
        } catch GatewayProductivityError.invalidResponse(let what) {
            XCTAssertEqual(what, "today")
        } catch {
            XCTFail("unexpected error \(error)")
        }
    }

    // MARK: - upcoming

    func testUpcomingSendsDaysAndDecodesDays() async throws {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/upcoming"] = .object([
            "from": .string("2026-12-25"),
            "to": .string("2027-01-07"),
            "timezone": .string("Europe/London"),
            "configured": .bool(true),
            "sources": .array([]),
            "days": .array([.object([
                "date": .string("2026-12-25"),
                "events": .array([sampleEvent]),
                "due": .array([sampleTask]),
                "routines": .array([.string("Morning brief")]),
                "proposed": .array([]),
                "flags": .array([.string("no_time")]),
            ])]),
            "worthPlanning": .array([]),
        ])
        let upcoming = try await GatewayWorkspace(fake).agendaUpcoming(days: 7)
        XCTAssertEqual(fake.calls.first?.params, .object(["days": .int(7)]))
        XCTAssertEqual(upcoming.from, "2026-12-25")
        XCTAssertEqual(upcoming.to, "2027-01-07")
        XCTAssertEqual(upcoming.days.count, 1)
        XCTAssertEqual(upcoming.days[0].routines, ["Morning brief"])
        XCTAssertEqual(upcoming.days[0].due.map(\.title), ["Send invoice"])
        XCTAssertEqual(upcoming.days[0].flags, ["no_time"])
        XCTAssertEqual(upcoming.days[0].events.map(\.id), ["ev1"])
    }

    func testUpcomingWithoutDaysSendsNoParamsAndClampsOutOfRange() async throws {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/upcoming"] = .object([
            "from": .string("a"), "to": .string("b"), "days": .array([]),
            "configured": .bool(true), "sources": .array([]),
        ])
        let service = GatewayWorkspace(fake)
        _ = try await service.agendaUpcoming()
        XCTAssertEqual(fake.calls.last?.params, .object([:]))
        _ = try await service.agendaUpcoming(days: 99)
        XCTAssertEqual(fake.calls.last?.params, .object(["days": .int(14)]))
        _ = try await service.agendaUpcoming(days: 0)
        XCTAssertEqual(fake.calls.last?.params, .object(["days": .int(1)]))
    }

    func testUpcomingMissingDaysIsAnInvalidResponse() async {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/upcoming"] = .object(["from": .string("a"), "to": .string("b")])
        do {
            _ = try await GatewayWorkspace(fake).agendaUpcoming()
            XCTFail("expected invalidResponse")
        } catch GatewayProductivityError.invalidResponse(let what) {
            XCTAssertEqual(what, "upcoming")
        } catch {
            XCTFail("unexpected error \(error)")
        }
    }

    // MARK: - tasks

    func testTasksDecodesSectionsAndOpenCount() async throws {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/tasks"] = .object([
            "openCount": .int(4),
            "timezone": .string("Europe/London"),
            "configured": .bool(true),
            "canAddTask": .bool(false),
            "sources": .array([]),
            "sections": .array([
                .object(["id": .string("today"), "total": .int(2), "tasks": .array([sampleTask])]),
                .object(["id": .string("later"), "total": .int(0), "tasks": .array([])]),
            ]),
            "proposals": .array([sampleProposal]),
        ])
        let tasks = try await GatewayWorkspace(fake).agendaTasks()
        XCTAssertEqual(fake.calls.map(\.method), ["_acpcode/productivity/tasks"])
        XCTAssertEqual(tasks.openCount, 4)
        XCTAssertFalse(tasks.canAddTask)
        XCTAssertEqual(tasks.sections.map(\.id), ["today", "later"])
        XCTAssertEqual(tasks.sections[0].total, 2)
        XCTAssertEqual(tasks.sections[0].tasks.map(\.id), ["t1"])
        XCTAssertEqual(tasks.sections[1].total, 0)
        XCTAssertEqual(tasks.proposals.map(\.id), ["p1"])
    }

    // MARK: - refresh

    func testRefreshDecodesCheckedAtAndSources() async throws {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/refresh"] = .object([
            "checkedAt": .string("2026-12-24T08:05:00+00:00"),
            "sources": .array([sampleSource]),
        ])
        let refresh = try await GatewayWorkspace(fake).agendaRefresh()
        XCTAssertEqual(fake.calls.map(\.method), ["_acpcode/productivity/refresh"])
        XCTAssertEqual(refresh.checkedAt, "2026-12-24T08:05:00+00:00")
        XCTAssertEqual(refresh.sources.map(\.name), ["Calendar"])
    }

    func testRefreshTooSoonKeepsTheReason() async {
        let fake = AgendaFakeGateway()
        fake.error = agendaRefusal(-32001, "refresh too soon", reason: "too_soon")
        do {
            _ = try await GatewayWorkspace(fake).agendaRefresh()
            XCTFail("expected a refusal")
        } catch GatewayProductivityError.rpc(let code, _, let reason) {
            XCTAssertEqual(code, -32001)
            XCTAssertEqual(reason, "too_soon")
        } catch {
            XCTFail("unexpected error \(error)")
        }
    }

    // MARK: - act: task_add

    func testAddTaskSendsTheClientIdAndDueDate() async throws {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/act"] = .object(["item": sampleTask])
        let clientId = "6F9619FF-8B86-D011-B42D-00C04FC964FF"
        let task = try await GatewayWorkspace(fake).addTask(title: "Send invoice", due: "2026-12-24", clientId: clientId)
        XCTAssertEqual(task.id, "t1")
        XCTAssertEqual(fake.calls.last?.params, .object([
            "action": .string("task_add"),
            "title": .string("Send invoice"),
            "clientId": .string(clientId),
            "due": .string("2026-12-24"),
        ]))
    }

    func testAddTaskWithoutDueOmitsIt() async throws {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/act"] = .object(["item": sampleTask])
        _ = try await GatewayWorkspace(fake).addTask(title: "Call", due: nil, clientId: "id-1")
        guard case .object(let params)? = fake.calls.last?.params else {
            return XCTFail("no params sent")
        }
        XCTAssertNil(params["due"])
        XCTAssertEqual(params["clientId"], .string("id-1"))
    }

    func testAddTaskRuleOffKeepsTheReason() async {
        let fake = AgendaFakeGateway()
        fake.error = agendaRefusal(-32001, "tool is off", reason: "rule_off")
        do {
            _ = try await GatewayWorkspace(fake).addTask(title: "Call", due: nil, clientId: "id-2")
            XCTFail("expected a refusal")
        } catch GatewayProductivityError.rpc(_, _, let reason) {
            XCTAssertEqual(reason, "rule_off")
        } catch {
            XCTFail("unexpected error \(error)")
        }
    }

    func testAddTaskWithoutItemIsAnInvalidResponse() async {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/act"] = .object([:])
        do {
            _ = try await GatewayWorkspace(fake).addTask(title: "Call", due: nil, clientId: "id-3")
            XCTFail("expected invalidResponse")
        } catch GatewayProductivityError.invalidResponse(let what) {
            XCTAssertEqual(what, "item")
        } catch {
            XCTFail("unexpected error \(error)")
        }
    }

    // MARK: - act: task_done

    func testCompleteTaskSendsServerAndItem() async throws {
        let fake = AgendaFakeGateway()
        fake.results["_acpcode/productivity/act"] = .object(["item": .object([
            "serverId": .string("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"),
            "id": .string("t1"),
            "title": .string("Send invoice"),
            "done": .bool(true),
            "doneAt": .string("2026-12-24T10:00:00+00:00"),
        ])])
        let task = try await GatewayWorkspace(fake).completeTask(serverId: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", itemId: "t1")
        XCTAssertTrue(task.done)
        XCTAssertEqual(task.doneAt, "2026-12-24T10:00:00+00:00")
        XCTAssertFalse(task.canComplete, "an absent flag reads as false")
        XCTAssertEqual(fake.calls.last?.params, .object([
            "action": .string("task_done"),
            "serverId": .string("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"),
            "itemId": .string("t1"),
        ]))
    }

    func testCompleteTaskNoMappingKeepsTheReason() async {
        let fake = AgendaFakeGateway()
        fake.error = agendaRefusal(-32001, "no mapping", reason: "no_mapping")
        do {
            _ = try await GatewayWorkspace(fake).completeTask(serverId: "s", itemId: "t")
            XCTFail("expected a refusal")
        } catch GatewayProductivityError.rpc(_, _, let reason) {
            XCTAssertEqual(reason, "no_mapping")
        } catch {
            XCTFail("unexpected error \(error)")
        }
    }

    // MARK: - connection

    func testDisconnectedMapsToDisconnected() async {
        let fake = AgendaFakeGateway()
        fake.error = ACPServiceError.disconnected
        do {
            _ = try await GatewayWorkspace(fake).agendaTasks()
            XCTFail("expected disconnected")
        } catch GatewayProductivityError.disconnected {
        } catch {
            XCTFail("unexpected error \(error)")
        }
    }
}
