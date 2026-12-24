import XCTest
@testable import ACPCode

/// Retry rules for an added task (bug fixes after the agenda audit). A refused task gets a new client id when the
/// person sends it again. A task whose outcome is unknown, or that was not sent yet, keeps its client id, so the
/// gateway never creates it twice. A queued task that was not sent waits, in order, and is not marked refused.
@MainActor
final class ProductivityRetryTests: XCTestCase {
    private var directory: URL!
    private var now: Date!

    override func setUp() async throws {
        try await super.setUp()
        directory = FileManager.default.temporaryDirectory.appendingPathComponent("retry-tests-\(UUID().uuidString)", isDirectory: true)
        now = Calendar.current.date(bySettingHour: 10, minute: 0, second: 0, of: Date())!
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
        try await super.tearDown()
    }

    // MARK: - Composer

    private func composer(_ service: FlakyProductivityService, text: String) -> ProductivityComposerModel {
        let model = ProductivityComposerModel(service: service)
        model.draft = text
        return model
    }

    func testAFinalRefusalGetsANewClientIdWhenTheSameTextIsSentAgain() async {
        let service = FlakyProductivityService(now: now)
        service.scriptedAddErrors = [ProductivityError.refused("Tasks are not set up on your Mac.")]
        let model = composer(service, text: "Buy milk")

        let first = await model.addTask()
        XCTAssertNil(first)
        XCTAssertEqual(model.errorMessage, "Tasks are not set up on your Mac.")
        XCTAssertEqual(model.draft, "Buy milk", "a refused task keeps its text")

        let second = await model.addTask()
        XCTAssertNotNil(second)
        XCTAssertEqual(service.addClientIds.count, 2)
        XCTAssertNotEqual(service.addClientIds[0], service.addClientIds[1],
                          "a deliberate new send after a final refusal must not replay the stored refusal")
    }

    func testNoReplyIsFinalAndTellsThePersonToCheckTheirTasks() async {
        let service = FlakyProductivityService(now: now)
        service.scriptedAddErrors = [ProductivityError.refused("Your Mac couldn't confirm this. Check your tasks before trying again.")]
        let model = composer(service, text: "Call Sam")

        _ = await model.addTask()
        XCTAssertTrue(model.errorMessage?.contains("Check your tasks") == true, "\(model.errorMessage ?? "nil")")
        _ = await model.addTask()
        XCTAssertNotEqual(service.addClientIds[0], service.addClientIds[1])
    }

    func testAWaitingOutcomeKeepsTheSameClientIdWhenTheTextIsSentAgain() async {
        let service = FlakyProductivityService(now: now)
        service.scriptedAddErrors = [
            ProductivityError.offline,
            ProductivityError.notSent,
            ProductivityError.inProgress,
            ProductivityError.unconfirmed,
            URLError(.timedOut),
        ]
        let model = composer(service, text: "Water plants")

        for _ in 0..<5 {
            let result = await model.addTask()
            XCTAssertNil(result)
            XCTAssertEqual(model.draft, "Water plants", "a task that was not confirmed keeps its text")
        }
        XCTAssertEqual(service.addClientIds.count, 5)
        XCTAssertEqual(Set(service.addClientIds).count, 1, "one client id for every attempt of the same text")

        let sixth = await model.addTask()
        XCTAssertNotNil(sixth)
        XCTAssertEqual(Set(service.addClientIds).count, 1, "the success uses the same id too")
        XCTAssertEqual(model.draft, "")
    }

    func testChangingTheTextAfterAWaitingOutcomeUsesANewClientId() async {
        let service = FlakyProductivityService(now: now)
        service.scriptedAddErrors = [ProductivityError.notSent]
        let model = composer(service, text: "First")

        _ = await model.addTask()
        model.draft = "Second"
        _ = await model.addTask()
        XCTAssertNotEqual(service.addClientIds[0], service.addClientIds[1])
    }

    // MARK: - Pending queue

    func testANotSentItemStaysQueuedAndTheRestWaitInOrder() async {
        let service = FlakyProductivityService(now: now)
        service.scriptedAddErrors = [ProductivityError.notSent]
        let queue = PendingTaskQueue(now: { self.now })
        let one = queue.enqueue(title: "One")!
        let two = queue.enqueue(title: "Two")!

        let first = await queue.flush(service)
        XCTAssertEqual(first.sent, 0)
        XCTAssertEqual(first.refused, 0)
        XCTAssertTrue(first.waiting)
        XCTAssertEqual(queue.items.map(\.title), ["One", "Two"])
        XCTAssertNil(queue.items.first?.refusal)
        XCTAssertEqual(service.addClientIds, [one.id], "the pass stops at the first item that was not sent")

        let second = await queue.flush(service)
        XCTAssertEqual(second.sent, 2)
        XCTAssertTrue(queue.items.isEmpty)
        XCTAssertEqual(service.addClientIds, [one.id, one.id, two.id], "order is kept and each item keeps its id")
    }

    func testAnInProgressItemIsRetriedWithTheSameClientIdAndNotMarkedRefused() async {
        let service = FlakyProductivityService(now: now)
        service.scriptedAddErrors = [ProductivityError.inProgress]
        let queue = PendingTaskQueue(now: { self.now })
        let item = queue.enqueue(title: "Slow")!

        let first = await queue.flush(service)
        XCTAssertTrue(first.waiting)
        XCTAssertNil(queue.items.first?.refusal)

        _ = await queue.flush(service)
        XCTAssertTrue(queue.items.isEmpty)
        XCTAssertEqual(service.addClientIds, [item.id, item.id])
    }

    func testAnUnconfirmedItemIsMarkedNotResentAndDoesNotHoldBackTheRest() async {
        let service = FlakyProductivityService(now: now)
        service.scriptedAddErrors = [ProductivityError.unconfirmed]
        let queue = PendingTaskQueue(now: { self.now })
        let maybe = queue.enqueue(title: "Maybe")!
        let next = queue.enqueue(title: "Next")!

        let first = await queue.flush(service)
        XCTAssertEqual(first.sent, 1)
        XCTAssertEqual(first.refused, 1)
        XCTAssertFalse(first.waiting)
        XCTAssertEqual(queue.items.map(\.id), [maybe.id], "it stays on the phone for the person to check")
        XCTAssertEqual(queue.items.first?.refusal, ProductivityError.unconfirmed.message)

        _ = await queue.flush(service)
        XCTAssertEqual(service.addClientIds, [maybe.id, next.id], "it is not sent again")
    }

    func testAFinalRefusalOfAQueuedItemIsStillMarkedAndNotResent() async {
        let service = FlakyProductivityService(now: now)
        service.scriptedAddErrors = [ProductivityError.refused("Tasks are not set up on your Mac.")]
        let queue = PendingTaskQueue(now: { self.now })
        queue.enqueue(title: "Refused")

        let first = await queue.flush(service)
        XCTAssertEqual(first.refused, 1)
        XCTAssertFalse(first.waiting)
        XCTAssertEqual(queue.items.first?.refusal, "Tasks are not set up on your Mac.")
        _ = await queue.flush(service)
        XCTAssertEqual(service.addClientIds.count, 1)
    }
}
