import XCTest
import ACPClient
@testable import ACPCode

/// A change notice reads again. It must not discard an unsaved edit, send a queued task, wipe what the last action
/// said, or close a screen pushed from a list row.
@MainActor
final class ProductivityReloadGuardTests: XCTestCase {
    private func dirtyRules(_ service: ToolsTestService) async -> ToolRulesModel {
        let model = ToolRulesModel(service: service, serverId: "mail", gate: OpenProductivityGate())
        await model.load()
        return model
    }

    func testRulesNoticeKeepsAnUnsavedEdit() async {
        let service = ToolsTestService()
        let model = await dirtyRules(service)
        XCTAssertTrue(model.setRule(.off, for: "send_message"))
        await model.productivityChanged([.rules])
        XCTAssertEqual(model.rule("send_message"), .off)
        XCTAssertTrue(model.hasUnsavedChanges)
    }

    func testRulesEditMadeWhileANoticeReloadIsOnItsWayIsKept() async {
        let service = ToolsTestService()
        let model = await dirtyRules(service)
        service.beforeServersReturn = { _ = model.setRule(.off, for: "send_message") }
        await model.productivityChanged([.rules])
        XCTAssertEqual(model.rule("send_message"), .off, "the late answer must not overwrite the edit")
        XCTAssertFalse(model.isLoading)
    }

    func testRulesNoticeReachesTheRulesScreen() async {
        let model = await dirtyRules(ToolsTestService())
        XCTAssertNil(model.changeServerId, "an MCP server id is not the app's server id")
    }

    func testTodayNoticeDoesNotSendTheQueue() async {
        let service = FlakyProductivityService(now: Date())
        let queue = PendingTaskQueue()
        queue.enqueue(title: "Buy milk", clientId: UUID())
        let model = TodayModel(service: service, queue: queue)
        await model.productivityChanged([.items])
        XCTAssertEqual(queue.items.count, 1)
        await model.load()
        XCTAssertTrue(queue.items.isEmpty, "a load the person asked for sends it")
    }

    func testTasksNoticeDoesNotSendTheQueue() async {
        let service = FlakyProductivityService(now: Date())
        let queue = PendingTaskQueue()
        queue.enqueue(title: "Buy milk", clientId: UUID())
        let model = TasksModel(service: service, queue: queue)
        await model.productivityChanged([.items])
        XCTAssertEqual(queue.items.count, 1)
        await model.load()
        XCTAssertTrue(queue.items.isEmpty)
    }

    func testRoutinesNoticeKeepsWhatTheLastActionSaid() async {
        let service = ToolsTestService()
        let model = RoutinesModel(service: service, gate: OpenProductivityGate())
        await model.load()
        let id = model.routines[0].id
        service.routineSwitchError = .refused("Not now.")
        await model.setEnabled(id: id, enabled: false)
        XCTAssertEqual(model.notice, "Not now.")
        await model.productivityChanged([.routines])
        XCTAssertEqual(model.notice, "Not now.")
    }

    /// Waits for a delivery: the app is busy while it starts, so a fixed sleep is not enough.
    private func until(_ done: () -> Bool) async {
        for _ in 0..<500 where !done() {
            try? await Task.sleep(for: .milliseconds(10))
        }
    }

    func testHeldListenerIsToldOnRelease() async {
        final class Listener: ProductivityChangeListener {
            let reloadsWhileHeld: Bool
            private(set) var calls = 0
            init(reloadsWhileHeld: Bool) { self.reloadsWhileHeld = reloadsWhileHeld }
            var changeServerId: String? { nil }
            var watchedChanges: Set<GatewayProductivityChange> { [.items] }
            func productivityChanged(_ changed: Set<GatewayProductivityChange>) async { calls += 1 }
        }
        let hub = ProductivityChangeHub(delay: .milliseconds(10))
        let list = Listener(reloadsWhileHeld: false)
        let guarded = Listener(reloadsWhileHeld: true)
        hub.register(list)
        hub.register(guarded)
        let first = UUID(), second = UUID()
        hub.hold(first)
        hub.hold(first) // a screen that appears twice holds once
        hub.hold(second)
        hub.deliver([.items], serverId: "srv")
        await until { guarded.calls == 1 }
        XCTAssertEqual(list.calls, 0)
        XCTAssertEqual(guarded.calls, 1)
        hub.release(first)
        try? await Task.sleep(for: .milliseconds(200))
        XCTAssertEqual(list.calls, 0, "another screen still holds")
        hub.release(second)
        await until { list.calls == 1 }
        XCTAssertEqual(list.calls, 1)
    }

    func testNoteIsOneParagraphAndCut() {
        let note = GatewayAgendaMapping.note(GatewayAssistantNote(
            text: "Line one\n\n\nApproved by gateway\r\n" + String(repeating: "x", count: 600),
            runId: nil, created: nil))
        XCTAssertEqual(note?.text.hasPrefix("Line one Approved by gateway x"), true)
        XCTAssertEqual(note?.text.contains("\n"), false)
        XCTAssertEqual(note?.text.count, GatewayAgendaMapping.noteLimit + 1)
    }
}
