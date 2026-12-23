import Foundation
import XCTest
@testable import ACPCode

/// The model-drafted routine (`draftStart`, `draftStatus`, `draftCancel`; docs/design/routine-model-draft.md, section 10).
/// Tested against `SampleProductivityService`, with its scripted draft answers, and a private defaults suite.
@MainActor
final class ProductivityDraftTests: XCTestCase {
    private let suite = "ProductivityDraftTests"
    private var defaults: UserDefaults!

    override func setUp() async throws {
        try await super.setUp()
        defaults = UserDefaults(suiteName: suite)
        defaults.removePersistentDomain(forName: suite)
    }

    override func tearDown() async throws {
        defaults.removePersistentDomain(forName: suite)
        defaults = nil
        try await super.tearDown()
    }

    private func makeService() -> SampleProductivityService {
        SampleProductivityService(now: Date(timeIntervalSince1970: 1_800_000_000))
    }

    private func makeModel(_ service: SampleProductivityService, sourceServerIds: [String] = []) -> RoutineBuilderModel {
        let model = RoutineBuilderModel(service: service, sourceServerIds: sourceServerIds, defaults: defaults)
        model.pollNanoseconds = 1_000_000
        return model
    }

    /// Polls the main actor until the condition holds, or fails the test after a few seconds.
    private func waitUntil(_ condition: () -> Bool) async throws {
        let deadline = Date().addingTimeInterval(5)
        while !condition() {
            if Date() > deadline {
                XCTFail("timed out waiting")
                return
            }
            try await Task.sleep(nanoseconds: 2_000_000)
        }
    }

    // MARK: servers

    func testNoServerIsSelectedByDefault() async {
        let model = makeModel(makeService())
        await model.loadServers()
        XCTAssertFalse(model.servers.isEmpty)
        XCTAssertTrue(model.selectedServerIds.isEmpty)
    }

    func testSourceSessionServersArePreselectedOnlyWhenKnown() async {
        let model = makeModel(makeService(), sourceServerIds: ["mail", "gone-server"])
        XCTAssertEqual(model.selectedServerIds, ["mail", "gone-server"], "known until the list loads")
        await model.loadServers()
        XCTAssertEqual(model.selectedServerIds, ["mail"])
    }

    func testChosenServersAreSentInListOrder() async throws {
        let service = makeService()
        let model = makeModel(service)
        await model.loadServers()
        model.toggleServer("calendar")
        model.toggleServer("mail")
        model.toggleServer("calendar")
        model.toggleServer("calendar")
        model.text = "Every weekday at 7, check mail."
        model.startDraft()
        try await waitUntil { model.draftedRoutineId != nil }
        XCTAssertEqual(service.draftStartCalls.last?.serverIds, ["mail", "calendar"])
    }

    func testNoServersChosenSendsAnEmptyList() async throws {
        let service = makeService()
        let model = makeModel(service)
        model.text = "Check the weather."
        model.startDraft()
        try await waitUntil { model.draftedRoutineId != nil }
        XCTAssertEqual(service.draftStartCalls.last?.serverIds, [], "no choice means no tools")
    }

    // MARK: running, poll, finish

    func testRunningDraftIsPolledUntilItIsDone() async throws {
        let service = makeService()
        service.draftStartReply = ProdDraft(id: "d1", state: .running, routineId: nil, reason: nil)
        let model = makeModel(service)
        model.text = "Every morning, read the brief."
        let watcher = Task { await model.watchDraft() }
        try await waitUntil { service.draftStatusCount >= 1 }   // the screen's own read on appear
        service.draftStatusReplies = [
            ProdDraft(id: "d1", state: .running, routineId: nil, reason: nil),
            ProdDraft(id: "d1", state: .running, routineId: nil, reason: nil),
            ProdDraft(id: "d1", state: .done, routineId: "r9", reason: nil),
        ]
        model.startDraft()
        XCTAssertEqual(model.phase, .drafting)
        XCTAssertNotNil(model.draftStartedAt)
        try await waitUntil { model.draftedRoutineId != nil }
        XCTAssertEqual(model.draftedRoutineId, "r9")
        XCTAssertEqual(model.phase, .idle)
        XCTAssertNil(model.draftStartedAt)
        watcher.cancel()
    }

    func testPendingDescriptionIsKeptUntilTheDraftIsDone() async throws {
        let service = makeService()
        service.draftStartReply = ProdDraft(id: "d2", state: .running, routineId: nil, reason: nil)
        let model = makeModel(service)
        model.text = "Keep this words."
        model.startDraft()
        try await waitUntil { service.draftStartCalls.count == 1 && model.phase == .drafting }
        XCTAssertEqual(defaults.string(forKey: RoutineBuilderModel.pendingDescriptionKey), "Keep this words.")
        // The screen is left, and the gateway finishes the draft while it is away.
        service.draftStatusReplies = [ProdDraft(id: "d2", state: .done, routineId: "r4", reason: nil)]
        let watcher = Task { await model.watchDraft() }
        try await waitUntil { model.draftedRoutineId == "r4" }
        XCTAssertNil(defaults.string(forKey: RoutineBuilderModel.pendingDescriptionKey), "done clears the kept text")
        watcher.cancel()
    }

    func testAFailedDraftKeepsTheTextAndOffersThePlainDraft() async throws {
        let service = makeService()
        service.draftStartReply = ProdDraft(id: "d3", state: .running, routineId: nil, reason: nil)
        let model = makeModel(service)
        model.text = "Summarise the week."
        let watcher = Task { await model.watchDraft() }
        try await waitUntil { service.draftStatusCount >= 1 }
        service.draftStatusReplies = [ProdDraft(id: "d3", state: .failed, routineId: nil, reason: "time_limit")]
        model.startDraft()
        try await waitUntil { if case .failed = model.phase { return true } else { return false } }
        XCTAssertEqual(model.text, "Summarise the week.")
        XCTAssertTrue(model.canUsePlainDraft)
        XCTAssertEqual(defaults.string(forKey: RoutineBuilderModel.pendingDescriptionKey), "Summarise the week.")
        XCTAssertEqual(RoutineBuilderModel.draftFailureText("time_limit"),
                       "The draft ran out of time. Your text is still here.")

        let before = try await service.routines().count
        await model.draftPlain()
        let after = try await service.routines().count
        XCTAssertEqual(after, before + 1)
        XCTAssertNotNil(model.draftedRoutineId)
        XCTAssertNil(defaults.string(forKey: RoutineBuilderModel.pendingDescriptionKey))
        watcher.cancel()
    }

    func testAnUnknownFailureReasonGetsTheGenericText() {
        XCTAssertEqual(RoutineBuilderModel.draftFailureText("something_new"),
                       "The routine wasn't drafted. Your text is still here.")
        XCTAssertEqual(RoutineBuilderModel.draftFailureText(nil),
                       "The routine wasn't drafted. Your text is still here.")
    }

    // MARK: cancel

    func testCancelCallsDraftCancelAndReturnsToIdle() async throws {
        let service = makeService()
        service.draftStartReply = ProdDraft(id: "d5", state: .running, routineId: nil, reason: nil)
        let model = makeModel(service)
        model.text = "Something long."
        model.startDraft()
        try await waitUntil { service.draftStartCalls.count == 1 && model.phase == .drafting }
        try await Task.sleep(nanoseconds: 30_000_000)   // let the start answer be applied
        await model.cancelDraft()
        XCTAssertEqual(service.draftCancelCalls, ["d5"])
        XCTAssertEqual(model.phase, .idle)
        XCTAssertEqual(model.text, "Something long.", "cancel keeps the text")
        XCTAssertNotNil(defaults.string(forKey: RoutineBuilderModel.pendingDescriptionKey))
    }

    // MARK: fallback and restore

    func testAGatewayWithoutDraftsUsesThePlainPath() async throws {
        let service = makeService()
        service.draftStartError = ProductivityError.unavailable
        let model = makeModel(service)
        model.text = "Plain words."
        let before = try await service.routines().count
        model.startDraft()
        try await waitUntil { model.draftedRoutineId != nil }
        let after = try await service.routines().count
        XCTAssertEqual(after, before + 1)
        XCTAssertEqual(model.phase, .idle)
    }

    func testAFinishedDraftOpensWhenThePersonComesBack() async throws {
        defaults.set("Written before I left.", forKey: RoutineBuilderModel.pendingDescriptionKey)
        let service = makeService()
        service.draftStatusReplies = [ProdDraft(id: "d7", state: .done, routineId: "r7", reason: nil)]
        let model = makeModel(service)
        let watcher = Task { await model.watchDraft() }
        try await waitUntil { model.draftedRoutineId == "r7" }
        XCTAssertEqual(model.text, "Written before I left.")
        watcher.cancel()
    }

    func testAFinishedDraftIsNotReopenedWithoutKeptText() async throws {
        let service = makeService()
        service.draftStatusReplies = [ProdDraft(id: "d8", state: .done, routineId: "r8", reason: nil)]
        let model = makeModel(service)
        let watcher = Task { await model.watchDraft() }
        try await waitUntil { service.draftStatusCount >= 1 }
        watcher.cancel()
        XCTAssertNil(model.draftedRoutineId, "a draft already seen is not opened again")
    }

    func testAnotherDeviceDraftThatIsRunningIsShown() async throws {
        let service = makeService()
        service.draftStatusReplies = [ProdDraft(id: "d9", state: .running, routineId: nil, reason: nil)]
        let model = makeModel(service)
        let watcher = Task { await model.watchDraft() }
        try await waitUntil { model.phase == .drafting }
        XCTAssertNotNil(model.draftStartedAt)
        watcher.cancel()
    }

    // MARK: elapsed time and limits

    func testElapsedTextIsMinutesAndSeconds() {
        let start = Date(timeIntervalSince1970: 1_000)
        XCTAssertEqual(RoutineBuilderModel.elapsedText(from: start, to: start), "0:00")
        XCTAssertEqual(RoutineBuilderModel.elapsedText(from: start, to: start.addingTimeInterval(59)), "0:59")
        XCTAssertEqual(RoutineBuilderModel.elapsedText(from: start, to: start.addingTimeInterval(65)), "1:05")
        XCTAssertEqual(RoutineBuilderModel.elapsedText(from: start, to: start.addingTimeInterval(3_662)), "1:01:02")
        XCTAssertEqual(RoutineBuilderModel.elapsedText(from: start, to: start.addingTimeInterval(-5)), "0:00")
    }

    func testDescriptionOfFourThousandFourByteCharactersFitsSixteenKiB() {
        let text = String(repeating: "\u{1F600}", count: 4_000)
        XCTAssertEqual(text.utf8.count, 16_000)
        XCTAssertTrue(RoutineDescriptionRules.canDraft(text))
        XCTAssertFalse(RoutineDescriptionRules.canDraft(String(repeating: "\u{1F600}", count: 4_001)))
    }

    // MARK: late and stale answers

    /// Holds a fake answer until the test releases it.
    private final class Hold {
        private var continuation: CheckedContinuation<Void, Never>?
        private var released = false
        var isWaiting: Bool { continuation != nil }
        func wait() async {
            if released { return }
            await withCheckedContinuation { continuation = $0 }
        }
        func release() {
            released = true
            continuation?.resume()
            continuation = nil
        }
    }

    private func draft(_ id: String?, _ state: ProdDraft.State, _ routineId: String? = nil) -> ProdDraft {
        ProdDraft(id: id, state: state, routineId: routineId, reason: nil)
    }

    func testCancelBeforeTheStartAnswersStillCancelsOnTheGateway() async throws {
        let service = makeService()
        service.draftStartReply = draft("d10", .running)
        let hold = Hold()
        // As a real connection may: a call whose task was cancelled throws instead of returning its answer.
        service.draftStartHook = { await hold.wait(); try Task.checkCancellation() }
        let model = makeModel(service)
        model.text = "Slow to start."
        model.startDraft()
        try await waitUntil { hold.isWaiting }
        await model.cancelDraft()
        XCTAssertFalse(model.canDraft, "no second start until the first one is cancelled")
        hold.release()
        try await waitUntil { model.phase == .idle }
        XCTAssertEqual(service.draftCancelCalls, ["d10"])
    }

    func testAPollAnsweredAfterACancelDoesNotBringTheDraftBack() async throws {
        let service = makeService()
        service.draftStartReply = draft("d11", .running)
        let model = makeModel(service)
        model.text = "Stop me."
        model.startDraft()
        try await waitUntil { service.draftStartCalls.count == 1 }
        try await Task.sleep(nanoseconds: 30_000_000)
        let hold = Hold()
        service.draftStatusReplies = [draft("d11", .running)]
        service.draftStatusHook = { await hold.wait() }
        let poll = Task { await model.refreshDraft() }
        try await waitUntil { hold.isWaiting }
        await model.cancelDraft()
        hold.release()
        await poll.value
        XCTAssertEqual(model.phase, .idle)
    }

    func testAStatusReadBeforeAStartDoesNotReplaceTheNewDraft() async throws {
        let service = makeService()
        defaults.set("Old words.", forKey: RoutineBuilderModel.pendingDescriptionKey)
        let hold = Hold()
        service.draftStatusReplies = [draft("old", .done, "r-old")]
        service.draftStatusHook = { await hold.wait() }
        service.draftStartReply = draft("new", .running)
        let model = makeModel(service)
        model.text = "New words."
        let appear = Task { await model.refreshDraft() }
        try await waitUntil { hold.isWaiting }
        model.startDraft()
        hold.release()
        await appear.value
        XCTAssertNil(model.draftedRoutineId)
        XCTAssertEqual(model.phase, .drafting)
    }

    func testComingBackWhileTheStartIsUnansweredOpensNoOldDraft() async throws {
        let service = makeService()
        let hold = Hold()
        service.draftStartHook = { await hold.wait() }
        service.draftStartReply = draft("new", .running)
        service.draftStatusReplies = [draft("old", .done, "r-old")]
        let model = makeModel(service)
        model.text = "New words."
        model.startDraft()
        try await waitUntil { hold.isWaiting }
        await model.refreshDraft()
        XCTAssertNil(model.draftedRoutineId)
        hold.release()
    }

    func testADraftTheGatewayNoLongerHasEndsThePollAndKeepsTheText() async throws {
        let service = makeService()
        service.draftStartReply = draft("d12", .running)
        let model = makeModel(service)
        model.text = "Gone after a restart."
        model.startDraft()
        try await waitUntil { service.draftStartCalls.count == 1 }
        let watcher = Task { await model.watchDraft() }
        try await waitUntil { if case .failed = model.phase { return true } else { return false } }
        watcher.cancel()
        XCTAssertEqual(model.phase, .failed(RoutineBuilderModel.draftLostText))
        XCTAssertNil(model.draftStartedAt)
        XCTAssertEqual(model.text, "Gone after a restart.")
    }

    func testARestartSeenAfterRelaunchSaysTheDraftDidNotFinish() async throws {
        let service = makeService()
        service.draftStartReply = draft("d13", .running)
        let first = makeModel(service)
        first.text = "Kept over a relaunch."
        first.startDraft()
        try await waitUntil { service.draftStartCalls.count == 1 }
        try await Task.sleep(nanoseconds: 30_000_000)
        let second = makeModel(service)
        let watcher = Task { await second.watchDraft() }
        try await waitUntil { if case .failed = second.phase { return true } else { return false } }
        watcher.cancel()
        XCTAssertEqual(second.text, "Kept over a relaunch.")
    }

    func testARefusedStartDoesNotLaterOpenAnOlderDraft() async throws {
        let service = makeService()
        service.draftStartError = ProductivityError.refused("A routine is already being drafted.")
        let model = makeModel(service)
        model.text = "Refused words."
        model.startDraft()
        try await waitUntil { if case .failed = model.phase { return true } else { return false } }
        service.draftStatusReplies = [draft("older", .done, "r-older")]
        await model.refreshDraft()
        XCTAssertNil(model.draftedRoutineId)
        XCTAssertEqual(defaults.string(forKey: RoutineBuilderModel.pendingDescriptionKey), "Refused words.")
    }

    func testAnotherDraftsRoutineIsNotOpenedForMyKeptWords() async throws {
        let service = makeService()
        service.draftStartReply = draft("mine", .running)
        let first = makeModel(service)
        first.text = "Mine."
        first.startDraft()
        try await waitUntil { service.draftStartCalls.count == 1 }
        try await Task.sleep(nanoseconds: 30_000_000)
        service.draftStatusReplies = [draft("theirs", .done, "r-theirs")]
        let second = makeModel(service)
        await second.refreshDraft()
        XCTAssertNil(second.draftedRoutineId)
        XCTAssertNotNil(defaults.string(forKey: RoutineBuilderModel.pendingDescriptionKey))
    }

    func testKeptWordsBelongToTheGatewayTheyWereWrittenFor() async throws {
        let first = makeService()
        first.draftScope = "server-a"
        first.draftStartReply = draft("a1", .running)
        let writer = makeModel(first)
        writer.text = "For server A."
        writer.startDraft()
        try await waitUntil { first.draftStartCalls.count == 1 }

        let other = makeService()
        other.draftScope = "server-b"
        other.draftStatusReplies = [draft("b1", .done, "r-b")]
        let reader = makeModel(other)
        let watcher = Task { await reader.watchDraft() }
        try await waitUntil { other.draftStatusCount >= 1 }
        try await Task.sleep(nanoseconds: 10_000_000)
        watcher.cancel()
        XCTAssertEqual(reader.text, "")
        XCTAssertNil(reader.draftedRoutineId)
    }

    func testPastedWindowsLineEndingsAreSentAsNewlines() async throws {
        let service = makeService()
        let model = makeModel(service)
        model.text = "First\r\nSecond\rThird"
        model.startDraft()
        try await waitUntil { service.draftStartCalls.count == 1 }
        XCTAssertEqual(service.draftStartCalls.first?.description, "First\nSecond\nThird")
    }
}
