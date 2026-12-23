import Foundation
import Testing
import XCTest
#if canImport(UIKit)
import UIKit
#endif
@testable import ACPCode

/// long-thread-performance-plan, section 3: the chat list shows the last 200 rows, the model keeps all of them.
struct ChatWindowTests {
    private func rows(_ count: Int) -> [ChatEntry] {
        (0..<count).map { ChatEntry.userText(messageId: UUID(), text: "row \($0)") }
    }

    private func approval(index: Int, status: String = "completed") -> ChatEntry {
        let segment = AssistantSegment(
            kind: .toolCall,
            text: "run",
            toolCall: ToolCallDisplay(
                toolCallId: "tool-\(index)",
                title: "Run command",
                kind: "execute",
                status: status,
                approvalRequestId: .int(index)
            )
        )
        return ChatEntry.toolCall(messageId: UUID(), segment: segment, isStreaming: false)
    }

    @Test func defaultWindowIsTheLastPageSize() {
        #expect(ChatWindow.pageSize == 200)
        #expect(ChatWindow().startIndex(in: rows(0)) == 0)
        #expect(ChatWindow().startIndex(in: rows(199)) == 0)
        #expect(ChatWindow().startIndex(in: rows(200)) == 0)
        #expect(ChatWindow().startIndex(in: rows(201)) == 1)
        #expect(ChatWindow().startIndex(in: rows(1100)) == 900)
    }

    @Test func oneTurnWithManyToolCallsIsCutByRows() {
        let messageId = UUID()
        let entries = (0..<800).map { index -> ChatEntry in
            let segment = AssistantSegment(
                kind: .toolCall,
                text: "tool \(index)",
                toolCall: ToolCallDisplay(toolCallId: "tc\(index)", title: "Read file \(index)", kind: "read", status: "completed")
            )
            return ChatEntry.toolCall(messageId: messageId, segment: segment, isStreaming: false)
        }
        let start = ChatWindow().startIndex(in: entries)
        #expect(entries.count - start == 200)
    }

    @Test func heldIdStaysWhenRowsAreAppended() {
        let first = rows(300)
        var window = ChatWindow()
        window.hold(first, anchor: true)
        #expect(window.startId == first[100].id)

        let grown = first + rows(50)
        #expect(window.startIndex(in: grown) == 100)
        window.hold(grown, anchor: true)
        #expect(window.startId == first[100].id)
    }

    @Test func goneIdFallsBackToTheDefaultWindow() {
        var window = ChatWindow(startId: "message.gone.userText")
        let entries = rows(500)
        #expect(window.startIndex(in: entries) == 300)
        window.hold(entries, anchor: true)
        #expect(window.startId == entries[300].id)
    }

    @Test func openApprovalOlderThanTheWindowExtendsIt() {
        var entries = rows(500)
        entries[10] = approval(index: 10)
        #expect(ChatWindow().startIndex(in: entries) == 10)

        // A finished tool call with no approval id is not an open approval, whatever its status says.
        var plain = rows(500)
        plain[10] = ChatEntry.toolCall(
            messageId: UUID(),
            segment: AssistantSegment(kind: .toolCall, text: "read", toolCall: ToolCallDisplay(toolCallId: "p", title: "Read", kind: "read", status: "completed")),
            isStreaming: false
        )
        #expect(ChatWindow().startIndex(in: plain) == 300)
    }

    @Test func openApprovalIsFoundWhateverItsStatus() {
        // The approval id stays set after a later update changes the status, so the window still finds it.
        var entries = rows(500)
        entries[40] = approval(index: 40, status: "in_progress")
        #expect(ChatWindow().startIndex(in: entries) == 40)
    }

    @Test func replayKeepsTheWindowSlidingUntilAnchored() {
        let all = rows(500)
        var window = ChatWindow()
        for count in 1...500 {
            window.hold(Array(all.prefix(count)), anchor: false)
            #expect(window.startId == nil)
        }
        #expect(window.startIndex(in: all) == 300)

        window.hold(all, anchor: true)
        #expect(window.startId == all[300].id)
        #expect(all.count - window.startIndex(in: all) == 200)
    }

    @Test func showEarlierMovesTheWindowByAPageAndStopsAtTheTop() {
        let entries = rows(1100)
        var window = ChatWindow()
        #expect(window.startIndex(in: entries) == 900)
        window.showEarlier(entries)
        #expect(window.startIndex(in: entries) == 700)
        window.showEarlier(entries)
        window.showEarlier(entries)
        window.showEarlier(entries)
        #expect(window.startIndex(in: entries) == 100)
        window.showEarlier(entries)
        #expect(window.startIndex(in: entries) == 0)
        window.showEarlier(entries)
        #expect(window.startIndex(in: entries) == 0)
    }

    @Test func resubscribeKeepsTheReadersWindow() {
        let entries = rows(700)
        var window = ChatWindow()
        window.hold(entries, anchor: true)
        window.showEarlier(entries)
        #expect(window.startIndex(in: entries) == 300)

        // A reconnect or a gap replays with `anchor` false. The rows being read stay.
        window.hold(entries + rows(5), anchor: false)
        #expect(window.startIndex(in: entries + rows(5)) == 300)
    }

    @Test func showEarlierDuringAReplayStays() {
        let entries = rows(700)
        var window = ChatWindow()
        window.hold(entries, anchor: false)
        window.showEarlier(entries)
        window.hold(entries, anchor: false)
        #expect(window.startIndex(in: entries) == 300)
    }

    @Test func emptyTranscriptClearsTheHeldId() {
        var window = ChatWindow(startId: "message.some.userText")
        window.hold([], anchor: true)
        #expect(window.startId == nil)
        #expect(window.startIndex(in: []) == 0)
    }
}

#if canImport(UIKit)
@MainActor
final class ChatWindowViewTests: XCTestCase {
    private func makeList() -> HighPerformanceChatListView {
        HighPerformanceChatListView(frame: CGRect(x: 0, y: 0, width: 320, height: 480))
    }

    /// Runs the main run loop until `condition` holds or the timeout passes. Renders are queued on a background queue.
    private func waitUntil(timeout: TimeInterval = 5, _ condition: () -> Bool) -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while !condition(), Date() < deadline {
            RunLoop.main.run(until: Date().addingTimeInterval(0.02))
        }
        return condition()
    }

    private func findView(in root: UIView, matching predicate: (UIView) -> Bool) -> UIView? {
        if predicate(root) { return root }
        for subview in root.subviews {
            if let match = findView(in: subview, matching: predicate) { return match }
        }
        return nil
    }

    func testShowEarlierKeepsTheReadersPlace() {
        let list = makeList()
        let messages = (0..<500).map { ChatMessage(role: .user, content: "Row \($0)", isStreaming: false) }
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 201 }, "the last 200 rows and the top row render")
        list.layoutIfNeeded()

        list.scrollToTopForTesting()
        list.layoutIfNeeded()
        guard let before = list.firstVisibleContentRowForTesting() else {
            XCTFail("a content row is visible at the top")
            return
        }

        guard let button = findView(in: list, matching: { ($0 as? UIButton)?.accessibilityIdentifier == "chatShowEarlier" }) as? UIButton else {
            XCTFail("the Show earlier button is on screen")
            return
        }
        button.sendActions(for: .touchUpInside)
        list.layoutIfNeeded()

        XCTAssertEqual(list.renderedEntryIdsForTesting.count, 401, "one page of 200 rows is added above")
        let offsetAfter = list.rowRectForTesting(id: before.id).minY - list.contentOffsetYForTesting
        XCTAssertEqual(offsetAfter, before.offset, accuracy: 1, "the row the reader was on stays where it was")
    }

    func testCollapsedThoughtIsNotParsed() {
        let list = makeList()
        let thought = AssistantSegment(kind: .thought, text: "Private reasoning that stays collapsed")
        let answer = AssistantSegment(kind: .message, text: "Visible answer")
        let message = ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [thought, answer])
        list.render(messages: [message], animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 2 }, "both rows render")
        list.layoutIfNeeded()

        let thoughtId = "message.\(message.id.uuidString).assistantThought.\(thought.id.uuidString)"
        let answerId = "message.\(message.id.uuidString).assistantMarkdown.\(answer.id.uuidString)"
        XCTAssertFalse(list.markdownCacheForTesting.contains(entryId: thoughtId), "a collapsed thought is not parsed")
        XCTAssertTrue(list.markdownCacheForTesting.contains(entryId: answerId), "the visible answer is parsed")
    }

    func testUnchangedRowsAreNotParsedAgain() {
        let list = makeList()
        let messages = (0..<3).map { index in
            ChatMessage(
                role: .assistant,
                content: "",
                isStreaming: false,
                segments: [AssistantSegment(kind: .message, text: "Reply \(index) with **bold** text")]
            )
        }
        list.render(messages: messages, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 3 }, "three rows render")
        let parsesAfterFirstRender = list.markdownCacheForTesting.parseCount
        XCTAssertEqual(parsesAfterFirstRender, 3, "each row is parsed once")

        let grown = messages + [
            ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [AssistantSegment(kind: .message, text: "Reply 3")]),
        ]
        list.render(messages: grown, animated: false)
        XCTAssertTrue(waitUntil { list.renderedEntryIdsForTesting.count == 4 }, "the new row renders")
        XCTAssertEqual(
            list.markdownCacheForTesting.parseCount - parsesAfterFirstRender,
            1,
            "only the new row is parsed; the three unchanged rows are not"
        )
    }
}
#endif
