#if canImport(UIKit)
import UIKit
import XCTest
@testable import ACPCode

/// ListViewKit 4.x measures only the rows near the screen (one extra viewport, in idle time). Other rows use an
/// estimated height. These tests check that the chat list still mounts every kind of row, keeps the bottom and the
/// reader's place, and updates a row's height when its text grows.
@MainActor
final class ChatListMeasurementTests: XCTestCase {
    private var windows: [UIWindow] = []

    override func tearDown() {
        windows.removeAll()
        super.tearDown()
    }

    private func makeList(height: CGFloat = 480) -> HighPerformanceChatListView {
        let frame = CGRect(x: 0, y: 0, width: 320, height: height)
        let window = UIWindow(frame: frame)
        let list = HighPerformanceChatListView(frame: frame)
        window.addSubview(list)
        window.isHidden = false
        windows.append(window)
        return list
    }

    /// Runs the main run loop until `condition` holds or the timeout passes. Renders are queued on a background queue.
    private func waitUntil(timeout: TimeInterval = 5, _ condition: () -> Bool) -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while !condition(), Date() < deadline {
            RunLoop.main.run(until: Date().addingTimeInterval(0.02))
        }
        return condition()
    }

    /// Lets idle-time work (measuring, scroll animation) run.
    private func settle(for seconds: TimeInterval) {
        RunLoop.main.run(until: Date().addingTimeInterval(seconds))
    }

    private func findView(in root: UIView, matching predicate: (UIView) -> Bool) -> UIView? {
        if predicate(root) { return root }
        for subview in root.subviews {
            if let match = findView(in: subview, matching: predicate) { return match }
        }
        return nil
    }

    private func userMessages(_ count: Int) -> [ChatMessage] {
        (0..<count).map { ChatMessage(role: .user, content: "Message \($0)", isStreaming: false) }
    }

    private func longText(_ words: Int, seed: String) -> String {
        (0..<words).map { "\(seed) word\($0)" }.joined(separator: " ")
    }

    private func sampleImage() -> ChatImageData {
        let image = UIGraphicsImageRenderer(size: CGSize(width: 4, height: 4)).image { context in
            UIColor.red.setFill()
            context.fill(CGRect(x: 0, y: 0, width: 4, height: 4))
        }
        return ChatImageData(from: ImageAttachment(id: UUID(), image: image, mimeType: "image/png", base64Data: "AAAA", originalSize: 4))
    }

    /// Distance between the bottom of the last row and the bottom of the visible area. Zero when the list is at the bottom.
    private func gapToBottom(_ list: HighPerformanceChatListView) -> CGFloat? {
        guard let lastId = list.renderedEntryIdsForTesting.last else { return nil }
        let maxY = list.rowRectForTesting(id: lastId).maxY
        return maxY - (list.contentOffsetYForTesting + list.bounds.height)
    }

    // MARK: - 1. Measuring a long transcript

    /// ListViewKit 4 measures the rows on screen when a snapshot is applied, and the others afterwards in short
    /// slices on the main run loop.
    func testOpeningALongTranscriptMeasuresOnlyTheRowsOnScreenFirst() {
        let list = makeList()
        list.render(messages: userMessages(250), animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count >= 200 }, "the last 200 rows render")

        let listed = list.renderedEntryIdsForTesting.count
        XCTAssertGreaterThan(list.rowsMeasuredByLastApplyForTesting, 0, "the rows on screen are measured")
        XCTAssertLessThan(list.rowsMeasuredByLastApplyForTesting, 50, "the apply does not measure all \(listed) rows")

        XCTAssertTrue(waitUntil { list.rowMeasurementCountForTesting >= listed }, "the rest are measured afterwards")
        list.layoutIfNeeded()
        let bottom = list.rowRectForTesting(id: list.renderedEntryIdsForTesting.last!).maxY
        XCTAssertEqual(bottom, list.contentOffsetYForTesting + list.bounds.height, accuracy: 2,
                       "measuring the rows above does not move the reader off the bottom")
    }

    /// Background measuring moves the scroll position before it updates the content size, so the at-bottom state
    /// (which drives the scroll-down button) must be checked again afterwards.
    func testBackgroundMeasuringDoesNotLeaveTheListReportingItIsNotAtTheBottom() {
        let list = makeList()
        var reports: [Bool] = []
        list.onAtBottomChanged = { reports.append($0) }
        list.render(messages: userMessages(250), animated: false)
        XCTAssertTrue(waitUntil { list.rowMeasurementCountForTesting >= 200 }, "every listed row is measured")
        _ = waitUntil(timeout: 0.5) { false }

        XCTAssertEqual(reports.last, true, "reports: \(reports)")
    }

    // MARK: - 2. Every row kind is mounted

    func testEveryEntryKindIsMountedWithItsRowView() {
        let list = makeList(height: 4000)

        let thought = AssistantSegment(kind: .thought, text: "Thinking it through")
        let plan = AssistantSegment(kind: .plan, text: "1. Read the code\n2. Change it")
        let markdown = AssistantSegment(kind: .message, text: "A **bold** reply")
        let tool = AssistantSegment(
            kind: .toolCall,
            text: "Read file",
            toolCall: ToolCallDisplay(toolCallId: "read-1", title: "Read file", kind: "read", status: "completed")
        )
        // A file change: a tool call whose kind is "edit" and that has a diff. It becomes a file-changes row.
        let edit = AssistantSegment(
            kind: .toolCall,
            text: "Edit src/app.swift",
            toolCall: ToolCallDisplay(
                toolCallId: "edit-1",
                title: "Edit src/app.swift",
                kind: "edit",
                status: "completed",
                output: "@@ -1 +1 @@\n-let a = 1\n+let a = 2"
            )
        )
        // A media row: a message segment that carries a placeholder (no image data needed).
        let media = AssistantSegment(
            kind: .message,
            text: "[image]",
            media: ForkMediaItem(content: .placeholder(title: "image", detail: "Not shown"))
        )

        let messages: [ChatMessage] = [
            ChatMessage(role: .user, content: "Hello", isStreaming: false),
            ChatMessage(role: .user, content: "", isStreaming: false, images: [sampleImage()]),
            ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [markdown]),
            ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [thought]),
            ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [plan]),
            ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [tool]),
            ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [edit]),
            ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [media]),
            ChatMessage(role: .system, content: "Connected", isStreaming: false),
            ChatMessage(role: .system, content: "Something failed", isStreaming: false, isError: true),
            // A streaming message with no segments gives the streaming indicator row.
            ChatMessage(role: .assistant, content: "", isStreaming: true, segments: []),
        ]

        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 11 }, "all 11 entries render, one per message")
        list.layoutIfNeeded()
        settle(for: 0.5)

        // Exact type match: PlanRowView and ErrorRowView are subclasses of MarkdownRowView and SystemRowView.
        func mounted<T: UIView>(_ kind: T.Type) -> Bool {
            findView(in: list, matching: { Swift.type(of: $0) == T.self }) != nil
        }

        XCTAssertTrue(mounted(UserTextRowView.self), "user text row")
        XCTAssertTrue(mounted(UserImagesRowView.self), "user images row")
        XCTAssertTrue(mounted(MarkdownRowView.self), "assistant markdown row")
        XCTAssertTrue(mounted(ThoughtRowView.self), "thought row")
        XCTAssertTrue(mounted(PlanRowView.self), "plan row (new subclass of MarkdownRowView)")
        XCTAssertTrue(mounted(ToolCallRowView.self), "tool call row")
        XCTAssertTrue(mounted(FileChangesRowView.self), "file changes row")
        XCTAssertTrue(mounted(ForkMediaRowView.self), "media row")
        XCTAssertTrue(mounted(SystemRowView.self), "system row")
        XCTAssertTrue(mounted(ErrorRowView.self), "error row (new subclass of SystemRowView)")
        XCTAssertTrue(mounted(StreamingIndicatorRowView.self), "streaming indicator row")
    }

    // MARK: - 3. Bottom stays pinned when a long reply is appended

    func testAppendingALongReplyKeepsTheListAtTheBottom() {
        let list = makeList()
        var messages = userMessages(30)
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 30 }, "the transcript renders")
        list.layoutIfNeeded()
        settle(for: 0.3)
        XCTAssertLessThanOrEqual(abs(gapToBottom(list) ?? .greatestFiniteMagnitude), 2, "precondition: the list starts at the bottom")

        messages.append(ChatMessage(
            role: .assistant,
            content: "",
            isStreaming: false,
            segments: [AssistantSegment(kind: .message, text: longText(400, seed: "reply"))]
        ))
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 31 }, "the long reply renders")
        list.layoutIfNeeded()
        settle(for: 0.5)

        let gap = gapToBottom(list) ?? .greatestFiniteMagnitude
        XCTAssertLessThanOrEqual(abs(gap), 2, "the last row's bottom is at the bottom of the visible area")
    }

    // MARK: - 4. A visible row grows when its text grows

    func testGrowingTheTextOfAVisibleRowIncreasesItsHeight() {
        let list = makeList()
        let segment = AssistantSegment(kind: .message, text: "Short reply")
        var message = ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [segment])
        list.render(messages: [message], animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 1 }, "the row renders")
        list.layoutIfNeeded()
        settle(for: 0.3)

        let rowId = list.renderedEntryIdsForTesting[0]
        let before = list.rowRectForTesting(id: rowId).height

        // Same segment id, so the same row id; only the content changes.
        message.segments[0].text = longText(120, seed: "grown")
        list.render(messages: [message], animated: false)
        let grew = waitUntil { list.rowRectForTesting(id: rowId).height > before + 10 }
        XCTAssertTrue(grew, "the row's height grows after its text grows")
        XCTAssertEqual(list.renderedEntryIdsForTesting, [rowId], "the row keeps its id")
    }

    // MARK: - 5. A reader who scrolled up is not moved by a new message

    func testAfterScrollingToTheTopAnAppendedMessageDoesNotMoveTheReader() {
        let list = makeList()
        var messages = userMessages(60)
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 60 }, "the transcript renders")
        list.layoutIfNeeded()

        list.scrollToTopForTesting()
        list.layoutIfNeeded()
        settle(for: 0.3)

        // A drag begins: the list stops holding the bottom, as it does for a person's drag.
        guard let scrollView = findView(in: list, matching: { $0 is UIScrollView }) as? UIScrollView else {
            XCTFail("the list's scroll view is in the view tree")
            return
        }
        list.scrollViewWillBeginDragging(scrollView)
        let offsetBefore = list.contentOffsetYForTesting

        messages.append(ChatMessage(
            role: .assistant,
            content: "",
            isStreaming: false,
            segments: [AssistantSegment(kind: .message, text: longText(400, seed: "late"))]
        ))
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 61 }, "the new message renders")
        list.layoutIfNeeded()
        settle(for: 0.5)

        XCTAssertEqual(list.contentOffsetYForTesting, offsetBefore, accuracy: 1, "the reader's offset is unchanged")
    }

    /// The rows added above start at an estimated height and are measured later, in the background. The reader's
    /// row must stay where it was once they all have their real heights.
    func testShowEarlierKeepsTheReadersRowInPlaceWhileTheNewRowsAreMeasured() {
        let list = makeList()
        let messages = (0..<300).map {
            ChatMessage(role: .user, content: "Message \($0) " + longText($0 % 4 * 30, seed: "w"), isStreaming: false)
        }
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.rowMeasurementCountForTesting >= 200 }, "the shown rows are measured")
        guard let scrollView = findView(in: list, matching: { $0 is UIScrollView }) as? UIScrollView else {
            XCTFail("the list's scroll view is in the view tree")
            return
        }
        list.scrollViewWillBeginDragging(scrollView)
        list.scrollToTopForTesting()
        list.layoutIfNeeded()
        settle(for: 0.3)
        guard let anchor = list.firstVisibleContentRowForTesting() else {
            XCTFail("a row is visible")
            return
        }
        let shownBefore = list.renderedEntryIdsForTesting.count

        list.showEarlierForTesting()
        XCTAssertTrue(waitUntil { list.rowMeasurementCountForTesting >= 300 }, "the added rows are measured")
        settle(for: 0.5)

        XCTAssertGreaterThan(list.renderedEntryIdsForTesting.count, shownBefore)
        XCTAssertEqual(
            list.rowRectForTesting(id: anchor.id).minY - list.contentOffsetYForTesting, anchor.offset, accuracy: 2,
            "the reader's row is where it was")
    }

    // MARK: - 6. Streaming growth and width changes keep the bottom

    /// A streaming reply grows in place: the same message and segment ids, with longer text on each render.
    /// After each step the last row's bottom must still be at the bottom of the visible area.
    func testAStreamingReplyKeepsTheListAtTheBottom() {
        let list = makeList()
        var messages = userMessages(60)
        let segment = AssistantSegment(kind: .message, text: longText(20, seed: "stream"))
        messages.append(ChatMessage(role: .assistant, content: "", isStreaming: true, segments: [segment]))
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 62 }, "60 prompts, the reply and the typing row")
        list.layoutIfNeeded()
        settle(for: 0.3)
        XCTAssertLessThanOrEqual(abs(gapToBottom(list) ?? .greatestFiniteMagnitude), 2, "precondition: the list starts at the bottom")

        // The typing row is last; the reply is the row above it.
        let replyId = list.renderedEntryIdsForTesting.dropLast().last!
        for step in 1...10 {
            // Same ChatMessage identity (the id is kept by mutating the var), so the row id stays the same.
            messages[messages.count - 1].segments[0].text = longText(20 + step * 40, seed: "stream")
            let before = list.rowRectForTesting(id: replyId).height
            list.render(messages: messages, animated: false)
            XCTAssertTrue(
                waitUntil { list.rowRectForTesting(id: replyId).height > before + 1 },
                "step \(step): the reply row grows after its text grows"
            )
            list.layoutIfNeeded()
            settle(for: 0.3)

            let gap = gapToBottom(list) ?? .greatestFiniteMagnitude
            XCTAssertLessThanOrEqual(abs(gap), 2, "step \(step): the last row's bottom is at the bottom of the visible area (gap \(gap))")
        }
        XCTAssertEqual(list.renderedEntryIdsForTesting.dropLast().last, replyId, "the streaming row keeps its id")
    }

    /// Changing the width re-lays out every row. The list must stay at the bottom, and no row may overlap the next.
    func testAWidthChangeKeepsTheListAtTheBottomWithoutOverlappingRows() {
        let list = makeList()
        let messages = (0..<250).map {
            ChatMessage(role: .user, content: "Message \($0) " + longText($0 % 4 * 30, seed: "w"), isStreaming: false)
        }
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.rowMeasurementCountForTesting >= 200 }, "at least 200 rows are measured")
        list.layoutIfNeeded()
        settle(for: 0.3)

        guard let window = list.superview as? UIWindow else {
            XCTFail("the list is in a window")
            return
        }
        let wider = CGRect(x: 0, y: 0, width: 480, height: 480)
        window.frame = wider
        list.frame = wider
        list.layoutIfNeeded()
        settle(for: 1)

        XCTAssertEqual(list.bounds.width, 480, accuracy: 0.5, "the list is now 480 pt wide")
        let gap = gapToBottom(list) ?? .greatestFiniteMagnitude
        XCTAssertLessThanOrEqual(abs(gap), 2, "after the width change the last row's bottom is at the bottom (gap \(gap))")

        let ids = list.renderedEntryIdsForTesting
        for (current, next) in zip(ids, ids.dropFirst()) {
            let maxY = list.rowRectForTesting(id: current).maxY
            let nextMinY = list.rowRectForTesting(id: next).minY
            XCTAssertLessThanOrEqual(maxY, nextMinY + 0.5, "row \(current) overlaps row \(next)")
        }
    }

    /// A reader who scrolled up so that a row is cut off at the top of the screen. Returns that row's id and its
    /// distance from the top of the visible area.
    private func readerCutsOff(
        _ list: HighPerformanceChatListView, rowAt position: Int, visibleBelowTop: CGFloat
    ) throws -> (id: String, offset: CGFloat) {
        let scrollView = try XCTUnwrap(findView(in: list, matching: { $0 is UIScrollView }) as? UIScrollView)
        list.scrollViewWillBeginDragging(scrollView)
        let id = list.renderedEntryIdsForTesting[position]
        list.setContentOffsetYForTesting(list.rowRectForTesting(id: id).maxY - visibleBelowTop)
        list.layoutIfNeeded()
        settle(for: 0.3)
        return (id, list.rowRectForTesting(id: id).minY - list.contentOffsetYForTesting)
    }

    private func screenOffset(_ list: HighPerformanceChatListView, id: String) -> CGFloat {
        list.rowRectForTesting(id: id).minY - list.contentOffsetYForTesting
    }

    /// "Show more" is at the end of the cut text. The revealed text must appear there, not above the screen.
    func testShowMoreOnACutReplyRevealsTheTextWhereTheButtonWas() throws {
        let list = makeList()
        var messages = userMessages(5)
        messages.append(ChatMessage(
            role: .assistant, content: "", isStreaming: false,
            segments: [AssistantSegment(kind: .message, text: longText(3000, seed: "long"))]
        ))
        messages.append(ChatMessage(role: .user, content: "The next prompt", isStreaming: false))
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 7 }, "the transcript renders")
        list.layoutIfNeeded()
        settle(for: 0.3)
        let row = try readerCutsOff(list, rowAt: 5, visibleBelowTop: 200)
        let heightBefore = list.rowRectForTesting(id: row.id).height

        list.showMoreForTesting(entryId: row.id)
        settle(for: 0.5)

        XCTAssertGreaterThan(list.rowRectForTesting(id: row.id).height, heightBefore, "the whole text shows")
        XCTAssertEqual(screenOffset(list, id: row.id), row.offset, accuracy: 2, "the row's top did not move")
    }

    /// A reply streams while the reader has scrolled up a little. The text being read must not move.
    func testAGrowingRowCutOffAtTheTopDoesNotMoveTheReader() throws {
        let list = makeList()
        var messages = userMessages(20)
        messages.append(ChatMessage(
            role: .assistant, content: "", isStreaming: true,
            segments: [AssistantSegment(kind: .message, text: longText(400, seed: "stream"))]
        ))
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 22 }, "prompts, reply and typing row")
        list.layoutIfNeeded()
        settle(for: 0.3)
        let row = try readerCutsOff(list, rowAt: 20, visibleBelowTop: 250)
        let heightBefore = list.rowRectForTesting(id: row.id).height

        messages[messages.count - 1].segments[0].text = longText(600, seed: "stream")
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.rowRectForTesting(id: row.id).height > heightBefore + 1 }, "the reply grows")
        settle(for: 0.3)

        XCTAssertEqual(screenOffset(list, id: row.id), row.offset, accuracy: 2, "the reader's place did not move")
    }

    /// The list library traps on a repeated row id, in release builds too.
    func testARepeatedMessageIsShownOnceInsteadOfCrashing() {
        let list = makeList()
        let message = ChatMessage(role: .user, content: "Twice", isStreaming: false)
        list.render(messages: [message, message], animated: false)

        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 1 }, "one row for the repeated message")
    }
}
#endif
