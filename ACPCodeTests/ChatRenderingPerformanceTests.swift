import Foundation
import XCTest
@testable import ACPCode

/// P0.2 of docs/design/text-performance-plan.md: baselines for the large-text path.
/// These use `measure {}` so Xcode records a baseline per machine. They assert only on correctness, never on a time,
/// so a slow CI machine cannot fail them. The numbers go into docs/RESULTS.md by hand.
final class ChatRenderingPerformanceTests: XCTestCase {
    /// `count` user/assistant pairs; each reply has a thought, a message of `paragraphs` paragraphs and one tool call.
    private func makeTranscript(pairs count: Int, paragraphs: Int = 4) -> [ChatMessage] {
        var messages: [ChatMessage] = []
        for index in 0..<count {
            messages.append(ChatMessage(role: .user, content: "Question \(index): how does the cache behave?", isStreaming: false))
            let body = (0..<paragraphs).map { "Paragraph \($0) of reply \(index). " + String(repeating: "Some text that fills a line. ", count: 6) }
                .joined(separator: "\n\n")
            let toolCall = ToolCallDisplay(
                toolCallId: "tc\(index)",
                title: "Read: Sources/File\(index).swift",
                kind: "read",
                status: "completed",
                output: String(repeating: "line of tool output\n", count: 80)
            )
            messages.append(ChatMessage(
                role: .assistant,
                content: "",
                isStreaming: false,
                segments: [
                    AssistantSegment(kind: .thought, text: "Thinking about question \(index)."),
                    AssistantSegment(kind: .toolCall, text: toolCall.title, toolCall: toolCall),
                    AssistantSegment(kind: .message, text: body),
                ]
            ))
        }
        return messages
    }

    /// Maps a 500-pair transcript (1,000 messages), as `render` does on every streamed chunk.
    func testMapEntriesForLongTranscript() {
        let messages = makeTranscript(pairs: 500)
        let mapper = ChatEntryMapper()
        var count = 0
        measure {
            count = mapper.entries(from: messages).count
        }
        XCTAssertGreaterThan(count, 1000)
    }

    /// Maps a transcript whose last reply is one 200 KB message, the shape of a very long single answer.
    func testMapEntriesForOneHugeMessage() {
        var messages = makeTranscript(pairs: 20)
        let huge = String(repeating: "A long line of prose that keeps going and going.\n\n", count: 4_000)
        XCTAssertGreaterThan(huge.utf8.count, 190_000)
        messages.append(ChatMessage(
            role: .assistant,
            content: "",
            isStreaming: true,
            segments: [AssistantSegment(kind: .message, text: huge)]
        ))
        let mapper = ChatEntryMapper()
        var count = 0
        measure {
            count = mapper.entries(from: messages).count
        }
        XCTAssertGreaterThan(count, 0)
    }

    /// The diff between two renders of a long transcript where only the last message grew.
    func testRenderDiffForLongTranscriptWithOneChangedMessage() {
        var messages = makeTranscript(pairs: 500)
        messages.append(ChatMessage(role: .assistant, content: "", isStreaming: true, segments: [AssistantSegment(kind: .message, text: "start")]))
        let mapper = ChatEntryMapper()
        let old = mapper.entries(from: messages)
        messages[messages.count - 1].segments = [AssistantSegment(kind: .message, text: "start and more")]
        let new = mapper.entries(from: messages)
        var isEmpty = true
        measure {
            isEmpty = ChatRenderDiff.make(old: old, new: new).isEmpty
        }
        XCTAssertFalse(isEmpty)
    }

    /// A copy whose strings own new storage. `==` on two arrays that share storage returns at once (identity fast
    /// path) and `==` on equal strings that share a buffer is cheap too, so a plain copy would measure nothing.
    private func deepCopy(_ messages: [ChatMessage]) -> [ChatMessage] {
        func fresh(_ text: String) -> String { String(decoding: Array(text.utf8), as: UTF8.self) }
        return messages.map { message in
            var copy = message
            copy.content = fresh(message.content)
            copy.segments = message.segments.map { segment in
                var segmentCopy = segment
                segmentCopy.text = fresh(segment.text)
                segmentCopy.toolCall?.output = segment.toolCall?.output.map(fresh)
                return segmentCopy
            }
            return copy
        }
    }

    /// The whole-array compare `ChatTranscriptContainerView.updateUIView` does on each SwiftUI update. After a
    /// streamed chunk the new array differs from the old one only in the last message, so every earlier message is compared in full.
    func testMessageArrayEqualityForLongTranscript() {
        let messages = makeTranscript(pairs: 500)
        let copy = deepCopy(messages)
        XCTAssertFalse(messages.isEmpty)
        var equal = false
        measure {
            equal = messages == copy
        }
        XCTAssertTrue(equal)
    }
}
