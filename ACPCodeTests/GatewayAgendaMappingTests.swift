import Foundation
import XCTest
import ACP
import ACPClient
@testable import ACPCode

private let agendaServerA = "0123456789abcdef0123456789abcdef"

fileprivate func agendaEvent(
    id: String = "ev1",
    title: String = "Dentist",
    start: String = "2026-12-24T09:30:00Z",
    end: String = "2026-12-24T10:00:00Z",
    allDay: Bool = false,
    flags: [String] = []
) -> ACP.Value {
    .object([
        "serverId": .string(agendaServerA), "id": .string(id), "title": .string(title),
        "start": .string(start), "end": .string(end), "allDay": .bool(allDay),
        "location": .string("Room 2"), "people": .array([.string("Sam")]),
        "flags": .array(flags.map { .string($0) }),
    ])
}

fileprivate func agendaTask(
    id: String = "t1", title: String = "Send the form", due: String? = "2026-12-24",
    dueAllDay: Bool = true, done: Bool = false, canComplete: Bool = true
) -> ACP.Value {
    var row: [String: ACP.Value] = [
        "serverId": .string(agendaServerA), "id": .string(id), "title": .string(title),
        "dueAllDay": .bool(dueAllDay), "done": .bool(done), "canComplete": .bool(canComplete),
        "flags": .array([]), "origin": .string("Mail"),
    ]
    if let due { row["due"] = .string(due) }
    return .object(row)
}

fileprivate func agendaSource(_ kind: String, ok: Bool, errorCode: String? = nil) -> ACP.Value {
    var row: [String: ACP.Value] = [
        "serverId": .string(agendaServerA), "name": .string("Work calendar"), "kind": .string(kind),
        "ok": .bool(ok), "truncated": .bool(false),
    ]
    if let errorCode { row["errorCode"] = .string(errorCode) }
    return .object(row)
}


/// Today, Upcoming and Tasks on the live gateway (plan 13.5 to 13.8): the calls, the mapping into the screen models,
/// the dates in the gateway's zone, and the source and setup states. Uses the fake caller from
/// GatewayProductivityServiceTests.swift.
@MainActor
final class GatewayAgendaMappingTests: XCTestCase {
        private let london = TimeZone(identifier: "Europe/London")!

    /// The gateway's zone is process-wide (`ProdFormat`), so put the phone's own zone back for the other tests.
    override func tearDown() {
        ProdFormat.adopt(.current)
        super.tearDown()
    }

    private func makeService(_ caller: FakeWorkspaceCaller) -> GatewayProductivityService {
        GatewayProductivityService(workspace: GatewayWorkspace(caller), isCurrent: { true }, startSession: { _ in "s" })
    }

    private func midnightIn(_ year: Int, _ month: Int, _ day: Int, zone: TimeZone) -> Date {
        midnight(year, month, day, in: zone)
    }

    /// The midnight of `text` (YYYY-MM-DD) in a zone, as the tests expect it.
    private func midnight(_ year: Int, _ month: Int, _ day: Int, in zone: TimeZone) -> Date {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = zone
        return calendar.date(from: DateComponents(year: year, month: month, day: day))!
    }

    // MARK: Today

    func testTodayMapsEventsInTheGatewayZoneAndSortsThem() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/today") { _ in
            .object([
                "date": .string("2026-12-24"), "timezone": .string("Europe/London"),
                "configured": .bool(true), "canAddTask": .bool(true),
                "checkedAt": .string("2026-12-24T07:02:00Z"),
                "sources": .array([agendaSource("events", ok: true)]),
                "proposals": .array([]),
                "events": .array([
                    agendaEvent(id: "late", title: "Late", start: "2026-12-24T15:00:00Z", end: "2026-12-24T16:00:00Z"),
                    agendaEvent(id: "allday", title: "Holiday", start: "2026-12-24", end: "2026-12-25", allDay: true),
                ]),
                "tasks": .array([agendaTask(id: "t9")]),
                "notes": .array([]),
            ])
        }
        let today = try await makeService(caller).today()

        XCTAssertEqual(today.date, midnight(2026, 12, 24, in: london))
        XCTAssertTrue(today.configured)
        XCTAssertTrue(today.canAddTask)
        XCTAssertEqual(today.events.map(\.title), ["Holiday", "Late"])
        XCTAssertEqual(today.events.first?.isAllDay, true)
        XCTAssertEqual(today.events.first?.start, midnight(2026, 12, 24, in: london))
        XCTAssertEqual(today.events.last?.id, "\(agendaServerA)/late")
        XCTAssertEqual(today.events.last?.detail, "Room 2")
        XCTAssertEqual(today.tasks.map(\.id), ["\(agendaServerA)/t9"])
        XCTAssertEqual(today.tasks.first?.origin, "Mail")
        XCTAssertEqual(today.errors, [])
    }

    func testTodayCallsTheGatewayMethodWithNoParams() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/today") { _ in
            .object(["date": .string("2026-12-24"), "timezone": .string("Europe/London"), "configured": .bool(true),
                     "canAddTask": .bool(false), "sources": .array([]), "proposals": .array([]),
                     "events": .array([]), "tasks": .array([]), "notes": .array([])])
        }
        let today = try await makeService(caller).today()

        XCTAssertFalse(today.canAddTask)
        XCTAssertEqual(caller.methods, ["_acpcode/productivity/today"])
    }

    /// Today says itself whether a calendar is read: the sources it lists hold one of kind "events" (D-180). No second
    /// call is made for it.
    func testTheCalendarIsInUseOnlyWhenTodayReadsAnEventsSource() async throws {
        var rows: [ACP.Value] = [agendaSource("tasks", ok: true)]
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/today") { _ in
            .object(["date": .string("2026-12-24"), "timezone": .string("Europe/London"), "configured": .bool(true),
                     "canAddTask": .bool(true), "sources": .array(rows), "proposals": .array([]),
                     "events": .array([]), "tasks": .array([]), "notes": .array([])])
        }
        let tasksOnly = try await makeService(caller).today()
        XCTAssertFalse(tasksOnly.calendarInUse, "a task server is not a calendar")

        rows.append(agendaSource("events", ok: false, errorCode: "not_checked"))
        let both = try await makeService(caller).today()
        XCTAssertTrue(both.calendarInUse, "a calendar not read yet is still in use")
        XCTAssertEqual(Set(caller.methods), ["_acpcode/productivity/today"])
    }

    func testNotConfiguredIsReportedNotAsAnError() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/today") { _ in
            .object(["date": .string("2026-12-24"), "timezone": .string("Europe/London"), "configured": .bool(false),
                     "canAddTask": .bool(false), "sources": .array([]), "proposals": .array([]),
                     "events": .array([]), "tasks": .array([]), "notes": .array([])])
        }
        let today = try await makeService(caller).today()

        XCTAssertFalse(today.configured)
        XCTAssertTrue(today.events.isEmpty)
    }

    func testAFailedSourceBecomesPlainWordsAndOneLinePerKind() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/today") { _ in
            .object([
                "date": .string("2026-12-24"), "timezone": .string("Europe/London"), "configured": .bool(true),
                "canAddTask": .bool(true),
                "sources": .array([
                    agendaSource("events", ok: false, errorCode: "timeout"),
                    agendaSource("events", ok: false, errorCode: "tool_error"),
                    agendaSource("tasks", ok: false, errorCode: "shape"),
                    agendaSource("tasks", ok: true),
                ]),
                "proposals": .array([]), "events": .array([]), "tasks": .array([]), "notes": .array([]),
            ])
        }
        let today = try await makeService(caller).today()

        // Plain words that name the kind, never the server name, a tool name or the gateway's text.
        XCTAssertEqual(today.errors.map(\.source), ["Calendar", "Tasks"])
        XCTAssertFalse(today.errors.contains { $0.message.contains("tool") || $0.message.contains("timeout") })
    }

    func testDatesAreShownInTheGatewayZone() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/today") { _ in
            .object(["date": .string("2026-12-24"), "timezone": .string("Asia/Tokyo"), "configured": .bool(true),
                     "canAddTask": .bool(true), "sources": .array([]), "proposals": .array([]),
                     "events": .array([agendaEvent(id: "e", start: "2026-12-24T12:00:00Z", end: "2026-12-24T13:00:00Z")]),
                     "tasks": .array([]), "notes": .array([])])
        }
        let today = try await makeService(caller).today()

        // 12:00 UTC is 21:00 in Tokyo, whatever zone the phone is in.
        let start = try XCTUnwrap(today.events.first?.start)
        XCTAssertEqual(ProdFormat.calendar.component(.hour, from: start), 21)
        XCTAssertTrue(ProdFormat.time(start).contains("9:00"), ProdFormat.time(start))
        XCTAssertEqual(today.date, midnightIn(2026, 12, 24, zone: TimeZone(identifier: "Asia/Tokyo")!))
    }

    // MARK: Upcoming

    func testUpcomingMapsEveryDayWithItsRoutines() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/upcoming") { _ in
            .object([
                "from": .string("2026-12-25"), "to": .string("2026-12-26"), "timezone": .string("Europe/London"),
                "configured": .bool(true), "sources": .array([]),
                "days": .array([
                    .object([
                        "date": .string("2026-12-25"),
                        "events": .array([agendaEvent(id: "e1", start: "2026-12-25T10:00:00Z", end: "2026-12-25T11:00:00Z")]),
                        "due": .array([]), "routines": .array([.string("Morning brief")]),
                        "proposed": .array([]), "flags": .array([]),
                    ]),
                    .object([
                        "date": .string("2026-12-26"), "events": .array([]),
                        "due": .array([agendaTask(id: "t2", due: "2026-12-26")]), "routines": .array([]),
                        "proposed": .array([]), "flags": .array([]),
                    ]),
                ]),
                "worthPlanning": .array([]),
            ])
        }
        let days = try await makeService(caller).upcoming()

        XCTAssertEqual(days.count, 2)
        XCTAssertEqual(days[0].date, midnight(2026, 12, 25, in: london))
        XCTAssertEqual(days[0].routines, ["Morning brief"])
        XCTAssertEqual(days[0].events.count, 1)
        XCTAssertEqual(days[1].due.map(\.id), ["\(agendaServerA)/t2"])
        XCTAssertEqual(days[1].date, midnight(2026, 12, 26, in: london))
    }

    // MARK: Tasks

    func testTasksFlattenTheSectionsInOrderAndKeepCanComplete() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/tasks") { _ in
            .object([
                "openCount": .int(3), "timezone": .string("Europe/London"), "configured": .bool(true),
                "canAddTask": .bool(true), "sources": .array([]), "proposals": .array([]),
                "sections": .array([
                    .object(["id": .string("today"), "total": .int(1), "tasks": .array([agendaTask(id: "a")])]),
                    .object(["id": .string("week"), "total": .int(1), "tasks": .array([agendaTask(id: "b", canComplete: false)])]),
                    .object(["id": .string("later"), "total": .int(1), "tasks": .array([agendaTask(id: "c", due: nil, dueAllDay: false)])]),
                ]),
            ])
        }
        let tasks = try await makeService(caller).tasks()

        XCTAssertEqual(tasks.map(\.section), [.today, .week, .later])
        XCTAssertEqual(tasks.map(\.id), ["\(agendaServerA)/a", "\(agendaServerA)/b", "\(agendaServerA)/c"])
        XCTAssertEqual(tasks.map(\.canComplete), [true, false, true])
        XCTAssertNil(tasks[2].due)
    }

    func testDoneTaskKeepsItsDoneTime() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/tasks") { _ in
            .object([
                "openCount": .int(0), "timezone": .string("Europe/London"), "configured": .bool(true),
                "canAddTask": .bool(true), "sources": .array([]), "proposals": .array([]),
                "sections": .array([
                    .object(["id": .string("today"), "total": .int(1), "tasks": .array([
                        .object(["serverId": .string(agendaServerA), "id": .string("d"), "title": .string("Done one"),
                                 "dueAllDay": .bool(true), "done": .bool(true), "doneAt": .string("2026-12-24T08:00:00Z"),
                                 "canComplete": .bool(false), "flags": .array([])]),
                    ])]),
                ]),
            ])
        }
        let tasks = try await makeService(caller).tasks()

        XCTAssertNotNil(tasks.first?.doneAt)
        XCTAssertEqual(tasks.first?.canComplete, false)
    }

    // MARK: Writes

    func testAddTaskSendsTheTitleAndTheClientIdAndReturnsTheTask() async throws {
        let caller = FakeWorkspaceCaller()
        let clientId = UUID()
        caller.on("_acpcode/productivity/act") { _ in
            .object(["item": agendaTask(id: "new1", title: "Buy milk", due: nil, dueAllDay: false)])
        }
        let created = try await makeService(caller).addTask(title: "Buy milk", clientId: clientId)

        XCTAssertEqual(created.id, "\(agendaServerA)/new1")
        XCTAssertEqual(created.title, "Buy milk")
        let sent = caller.params(of: "_acpcode/productivity/act").first.flatMap { $0 }?.objectValue
        XCTAssertEqual(sent?["action"]?.stringValue, "task_add")
        XCTAssertEqual(sent?["title"]?.stringValue, "Buy milk")
        XCTAssertEqual(sent?["clientId"]?.stringValue, clientId.uuidString)
    }

    func testAddTaskReasonsSayWhetherNothingWasSentOrTheOutcomeIsUnknown() async {
        let cases: [(reason: String?, expected: ProductivityError)] = [
            ("not_sent", .notSent),
            ("in_progress", .inProgress),
        ]
        for item in cases {
            let caller = FakeWorkspaceCaller()
            caller.on("_acpcode/productivity/act") { _ in
                throw GatewayProductivityError.rpc(code: -32001, message: "GATEWAY TEXT", reason: item.reason)
            }
            do {
                _ = try await makeService(caller).addTask(title: "x", clientId: UUID())
                XCTFail("expected a failure for \(item.reason ?? "nil")")
            } catch let error as ProductivityError {
                XCTAssertEqual(error, item.expected, "\(item.reason ?? "nil")")
            } catch {
                XCTFail("wrong error \(error)")
            }
        }
    }

    func testANoReplyIsAFinalRefusalThatTellsThePersonToCheckTheirTasks() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/act") { _ in
            throw GatewayProductivityError.rpc(code: -32603, message: "GATEWAY TEXT", reason: "no_reply")
        }
        do {
            _ = try await makeService(caller).addTask(title: "x", clientId: UUID())
            XCTFail("expected a refusal")
        } catch let error as ProductivityError {
            guard case .refused(let text) = error else { return XCTFail("wrong error \(error)") }
            XCTAssertTrue(text.contains("Check your tasks"), text)
            XCTAssertFalse(text.contains("GATEWAY TEXT"))
        } catch {
            XCTFail("wrong error \(error)")
        }
    }

    func testAnUnreadableAddAnswerKeepsItsOutcomeUnknown() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/act") { _ in .object(["nothing": .string("here")]) }
        do {
            _ = try await makeService(caller).addTask(title: "x", clientId: UUID())
            XCTFail("expected a failure")
        } catch let error as ProductivityError {
            XCTAssertEqual(error, .unconfirmed)
        } catch {
            XCTFail("wrong error \(error)")
        }
    }

    func testAddTaskRefusedWhenTheRuleIsOffKeepsAPlainReason() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/act") { _ in
            throw GatewayProductivityError.rpc(code: -32001, message: "rule off", reason: "rule_off")
        }
        do {
            _ = try await makeService(caller).addTask(title: "x", clientId: UUID())
            XCTFail("expected a refusal")
        } catch let error as ProductivityError {
            guard case .refused(let text) = error else { return XCTFail("wrong error \(error)") }
            XCTAssertEqual(text, "Adding tasks is turned off on your Mac.")
        } catch {
            XCTFail("wrong error \(error)")
        }
    }

    func testCompleteTaskSplitsTheIdAndSendsTaskDone() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/act") { _ in .object(["item": agendaTask(id: "t1", done: true)]) }
        try await makeService(caller).completeTask(id: "\(agendaServerA)/t1")

        let sent = caller.params(of: "_acpcode/productivity/act").first.flatMap { $0 }?.objectValue
        XCTAssertEqual(sent?["action"]?.stringValue, "task_done")
        XCTAssertEqual(sent?["serverId"]?.stringValue, agendaServerA)
        XCTAssertEqual(sent?["itemId"]?.stringValue, "t1")
    }

    func testCompleteTaskWithAnUnknownIdSendsNothing() async {
        let caller = FakeWorkspaceCaller()
        do {
            try await makeService(caller).completeTask(id: "no-slash")
            XCTFail("expected a refusal")
        } catch {
            XCTAssertEqual(caller.methods, [])
        }
    }

    // MARK: Availability

    func testAGatewayWithoutTheMethodSaysUnavailable() async {
        let caller = FakeWorkspaceCaller()
        do {
            _ = try await makeService(caller).today()
            XCTFail("expected unavailable")
        } catch {
            XCTAssertEqual(error as? ProductivityError, .unavailable)
        }
    }
}

/// Review findings against the gateway as built (gateway/internal/server/agenda_api.go).
@MainActor
final class GatewayAgendaReviewTests: XCTestCase {
    override func tearDown() {
        ProdFormat.adopt(.current)
        super.tearDown()
    }

    private func makeService(_ caller: FakeWorkspaceCaller, isCurrent: @escaping () -> Bool = { true })
        -> GatewayProductivityService {
        GatewayProductivityService(workspace: GatewayWorkspace(caller), isCurrent: isCurrent, startSession: { _ in "s" })
    }

    private func todayAnswer(zone: String = "Europe/London", sources: [ACP.Value] = [], checkedAt: String? = nil,
                             events: [ACP.Value] = []) -> ACP.Value {
        var row: [String: ACP.Value] = [
            "date": .string("2026-12-24"), "timezone": .string(zone), "configured": .bool(true),
            "canAddTask": .bool(true), "sources": .array(sources), "proposals": .array([]),
            "events": .array(events), "tasks": .array([]), "notes": .array([]),
        ]
        if let checkedAt { row["checkedAt"] = .string(checkedAt) }
        return .object(row)
    }

    private func tasksAnswer(zone: String = "Europe/London", _ tasks: [ACP.Value] = []) -> ACP.Value {
        .object([
            "openCount": .int(tasks.count), "timezone": .string(zone), "configured": .bool(true),
            "canAddTask": .bool(true), "sources": .array([]), "proposals": .array([]),
            "sections": .array([.object(["id": .string("today"), "total": .int(tasks.count), "tasks": .array(tasks)])]),
        ])
    }

    /// A caller with everything the Tasks screen reads.
    private func tasksCaller(zone: String = "Europe/London", tasks: [ACP.Value] = []) -> FakeWorkspaceCaller {
        let caller = FakeWorkspaceCaller()
        let answer = tasksAnswer(zone: zone, tasks)
        let today = todayAnswer(zone: zone)
        caller.on("_acpcode/productivity/tasks") { _ in answer }
        caller.on("_acpcode/productivity/today") { _ in today }
        caller.on("_acpcode/proposals/list") { _ in .object(["proposals": .array([])]) }
        caller.on("_acpcode/productivity/refresh") { _ in
            .object(["checkedAt": .string("2026-12-24T07:00:00Z"), "sources": .array([])])
        }
        return caller
    }

    func testAnAddedTaskWithNoIdShowsNoRowAndAsksTheGatewayToReadAgain() async {
        let caller = tasksCaller()
        caller.on("_acpcode/productivity/act") { _ in
            .object(["item": agendaTask(id: "", title: "Buy milk", due: nil, dueAllDay: false)])
        }
        let model = TasksModel(service: makeService(caller))
        await model.load()
        await model.add(title: "Buy milk")

        XCTAssertTrue(model.tasks.isEmpty, "\(model.tasks.map(\.id))")
        XCTAssertEqual(caller.params(of: "_acpcode/productivity/refresh").count, 1)
        XCTAssertEqual(model.actionMessage, "Added. It shows after the next refresh.")
    }

    func testAWriteFailureNeverShowsTheGatewaysText() async {
        for reason in ["tool_error", "bad_reply", "no_reply", "server_offline", "unknown_item", "something_new"] {
            let caller = FakeWorkspaceCaller()
            caller.on("_acpcode/productivity/act") { _ in
                throw GatewayProductivityError.rpc(code: -32603, message: "GATEWAY TEXT", reason: reason)
            }
            do {
                try await makeService(caller).completeTask(id: "\(agendaServerA)/t1")
                XCTFail("expected a failure for \(reason)")
            } catch {
                let text = (error as? ProductivityError)?.message ?? "\(error)"
                XCTAssertFalse(text.contains("GATEWAY TEXT"), "\(reason): \(text)")
            }
        }
    }

    func testAReadFailureNeverShowsTheGatewaysText() async {
        let caller = FakeWorkspaceCaller()
        for method in ["today", "upcoming", "tasks"] {
            caller.on("_acpcode/productivity/\(method)") { _ in
                throw GatewayProductivityError.rpc(code: -32603, message: "GATEWAY TEXT", reason: nil)
            }
        }
        let service = makeService(caller)
        var texts: [String] = []
        do { _ = try await service.today() } catch { texts.append((error as? ProductivityError)?.message ?? "") }
        do { _ = try await service.upcoming() } catch { texts.append((error as? ProductivityError)?.message ?? "") }
        do { _ = try await service.tasks() } catch { texts.append((error as? ProductivityError)?.message ?? "") }
        XCTAssertEqual(texts.count, 3)
        XCTAssertFalse(texts.contains { $0.contains("GATEWAY TEXT") || $0.isEmpty }, "\(texts)")
    }

    func testAServerThatCannotBeReachedKeepsTheQueuedTaskForLaterWithoutRefusingIt() async {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/act") { _ in
            throw GatewayProductivityError.rpc(code: -32001, message: "no", reason: "server_offline")
        }
        let queue = PendingTaskQueue()
        queue.enqueue(title: "Later")
        _ = await queue.flush(makeService(caller))

        XCTAssertEqual(queue.items.count, 1)
        XCTAssertNil(queue.items.first?.refusal)
    }

    func testAChangedConnectionKeepsTheQueuedTask() async {
        let queue = PendingTaskQueue()
        queue.enqueue(title: "Later")
        let caller = FakeWorkspaceCaller()
        let outcome = await queue.flush(makeService(caller, isCurrent: { false }))

        XCTAssertNil(queue.items.first?.refusal)
        XCTAssertTrue(outcome.offline)
        XCTAssertEqual(caller.methods, [])
    }

    func testAQueuedTaskIsResentWithTheSameClientId() async {
        let caller = FakeWorkspaceCaller()
        var drop = true
        caller.on("_acpcode/productivity/act") { _ in
            if drop { throw GatewayProductivityError.disconnected }
            return .object(["item": agendaTask(id: "")])
        }
        let queue = PendingTaskQueue()
        queue.enqueue(title: "Later")
        let service = makeService(caller)
        _ = await queue.flush(service)
        drop = false
        _ = await queue.flush(service)

        let ids = caller.params(of: "_acpcode/productivity/act").map { $0?.objectValue?["clientId"]?.stringValue }
        XCTAssertEqual(ids.count, 2)
        XCTAssertEqual(ids.first, ids.last)
        XCTAssertTrue(queue.items.isEmpty)
    }

    func testAFirstReadStillRunningIsNotCalledAFailureOrChecked() async throws {
        let caller = FakeWorkspaceCaller()
        let answer = todayAnswer(sources: [agendaSource("events", ok: false, errorCode: "not_checked")])
        caller.on("_acpcode/productivity/today") { _ in answer }
        let today = try await makeService(caller).today()

        let error = try XCTUnwrap(today.errors.first)
        let line = TodayRows.sourceErrorLine(error, checkedAt: today.checkedAt)
        XCTAssertFalse(line.contains("didn't answer"), line)
        let checked = TodayRows.checkedLine(checkedAt: today.checkedAt, now: Date())
        XCTAssertEqual(checked, "Not checked yet")
    }

    func testADayWhoseMidnightIsSkippedByDaylightSavingStillParses() throws {
        let santiago = try XCTUnwrap(TimeZone(identifier: "America/Santiago"))
        let day = try XCTUnwrap(GatewayAgendaMapping.day("2026-09-06", zone: santiago))
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = santiago
        XCTAssertEqual(calendar.dateComponents([.month, .day], from: day), DateComponents(month: 9, day: 6))
    }

    func testAnAllDayEventSentAsAnInstantKeepsItsDayInTheGatewayZone() async throws {
        let caller = FakeWorkspaceCaller()
        let answer = todayAnswer(zone: "Pacific/Auckland", events: [
            agendaEvent(id: "a", start: "2026-12-24T00:00:00+13:00", end: "2026-12-25T00:00:00+13:00", allDay: true),
        ])
        caller.on("_acpcode/productivity/today") { _ in answer }
        let today = try await makeService(caller).today()

        XCTAssertEqual(today.events.first?.start, today.date)
    }

    func testDueTextUsesTheGatewayDayEvenWhenTheModelWasMadeBeforeTheFirstAnswer() async throws {
        // 09:00 UTC on the 24th is 23:00 on the 24th in Kiritimati (+14), so a task due the 25th is due tomorrow.
        let now = try XCTUnwrap(GatewayProductivityService.date("2026-12-24T09:00:00Z"))
        ProdFormat.adopt(TimeZone(identifier: "UTC")!)
        let caller = tasksCaller(zone: "Pacific/Kiritimati", tasks: [agendaTask(due: "2026-12-25")])
        let model = TasksModel(service: makeService(caller), now: { now })
        await model.load()

        let due = try XCTUnwrap(model.tasks.first?.due)
        XCTAssertNotEqual(model.dueText(due, hasOrigin: false), "Due today")
    }

    func testADoneTaskWithNoDoneTimeDoesNotInventOne() async {
        let caller = tasksCaller(tasks: [agendaTask(done: true)])
        let model = TasksModel(service: makeService(caller))
        await model.load()

        XCTAssertEqual(model.tasks.first.map(model.detail(for:)), "Done")
    }

    func testTasksShowsOnlyTaskSourceErrors() async {
        let caller = tasksCaller()
        let answer = todayAnswer(sources: [agendaSource("events", ok: false, errorCode: "timeout"),
                                           agendaSource("tasks", ok: false, errorCode: "timeout")])
        caller.on("_acpcode/productivity/today") { _ in answer }
        let model = TasksModel(service: makeService(caller))
        await model.load()

        XCTAssertEqual(model.sourceErrors.map(\.source), ["Tasks"])
    }

    func testGatewayClashAndEarlyFlagsReachTheUpcomingRows() async throws {
        let caller = FakeWorkspaceCaller()
        caller.on("_acpcode/productivity/upcoming") { _ in
            .object([
                "from": .string("2026-12-25"), "to": .string("2026-12-25"), "timezone": .string("Europe/London"),
                "configured": .bool(true), "sources": .array([]), "worthPlanning": .array([]),
                "days": .array([.object([
                    "date": .string("2026-12-25"), "events": .array([agendaEvent(flags: ["clash", "early"])]),
                    "due": .array([]), "routines": .array([]), "proposed": .array([]), "flags": .array([]),
                ])]),
            ])
        }
        let day = try await makeService(caller).upcoming()[0]
        guard case .event(let event) = UpcomingLogic.rows(for: day)[0] else { return XCTFail("no event row") }
        XCTAssertEqual(event.flags, [.clash, .early])
    }
}

extension GatewayAgendaReviewTests {
    func testPullToRefreshAsksTheGatewayThenReadsAndToleratesTooSoon() async {
        let caller = tasksCaller()
        let answer = todayAnswer()
        caller.on("_acpcode/productivity/today") { _ in answer }
        caller.on("_acpcode/productivity/refresh") { _ in
            throw GatewayProductivityError.rpc(code: -32001, message: "GATEWAY TEXT", reason: "too_soon")
        }
        let today = TodayModel(service: makeService(caller))
        await today.refresh()
        XCTAssertNil(today.errorMessage)
        XCTAssertEqual(caller.methods, ["_acpcode/productivity/refresh", "_acpcode/productivity/today"])

        let tasks = TasksModel(service: makeService(caller))
        await tasks.refresh()
        XCTAssertEqual(tasks.state, .loaded)
        XCTAssertNil(tasks.actionMessage)
    }

    func testAPlainLoadNeverAsksForARefresh() async {
        let caller = tasksCaller()
        await TasksModel(service: makeService(caller)).load()
        await TodayModel(service: makeService(caller)).load()

        XCTAssertTrue(caller.params(of: "_acpcode/productivity/refresh").isEmpty)
    }

    func testAQueuedTaskSurvivesTheScreenAndIsRemovedWithItsServer() throws {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: directory) }
        let server = UUID()
        let cache = ProductivityCache(directory: directory)
        let url = try cache.queueURL(serverId: server.uuidString)

        let first = TasksModel(service: makeService(FakeWorkspaceCaller()), queueURL: url)
        let queued = try XCTUnwrap(first.queue.enqueue(title: "Later"))
        let second = TasksModel(service: makeService(FakeWorkspaceCaller()), queueURL: url)
        XCTAssertEqual(second.queuedItems.map(\.id), [queued.id])

        ProductivityCache.forgetServer(server, directory: directory)
        XCTAssertFalse(FileManager.default.fileExists(atPath: url.path))
    }
}
