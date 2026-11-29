import Foundation
import XCTest
@testable import ACPCode

/// P2.2 / P2.3 benchmarks for docs/design/text-performance-plan.md. They model one streamed chunk on a long transcript:
/// the last message grows and nothing else changes. They assert only on correctness, never on a time.
/// `measure {}` records the wall-clock average that goes into the plan's results.
final class ChatIncrementalPerformanceTests: XCTestCase {
    private func makeTranscript(pairs count: Int) -> [ChatMessage] {
        var messages: [ChatMessage] = []
        for index in 0..<count {
            messages.append(ChatMessage(role: .user, content: "Question \(index): how does the cache behave?", isStreaming: false))
            let body = (0..<4).map { "Paragraph \($0) of reply \(index). " + String(repeating: "Some text that fills a line. ", count: 6) }
                .joined(separator: "\n\n")
            let toolCall = ToolCallDisplay(
                toolCallId: "tc\(index)",
                title: "Read: Sources/File\(index).swift",
                kind: "read",
                status: "completed",
                output: String(repeating: "line of tool output\n", count: 80)
            )
            messages.append(ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [
                AssistantSegment(kind: .thought, text: "Thinking about question \(index)."),
                AssistantSegment(kind: .toolCall, text: toolCall.title, toolCall: toolCall),
                AssistantSegment(kind: .message, text: body),
            ]))
        }
        messages.append(ChatMessage(role: .assistant, content: "", isStreaming: true, segments: [AssistantSegment(kind: .message, text: "start")]))
        return messages
    }

    private func streamChunks(mapper: ChatEntryMapper, transcript: [ChatMessage], chunks: Int) -> Int {
        var messages = transcript
        var total = 0
        for chunk in 0..<chunks {
            messages[messages.count - 1].segments[0].text += " chunk\(chunk)"
            total = mapper.entries(from: messages).count
        }
        return total
    }

    /// 20 streamed chunks on a 1,001-message transcript, with the old full mapping. This is the "before" shape.
    func testStreamedChunksOnLongTranscriptFullMapping() {
        let transcript = makeTranscript(pairs: 500)
        let mapper = ChatEntryMapper(cache: nil)
        var count = 0
        measure { count = streamChunks(mapper: mapper, transcript: transcript, chunks: 20) }
        XCTAssertGreaterThan(count, 1000)
    }

    /// The same 20 chunks through the memoized mapper (the production mapper). Primed so the first chunk is not a
    /// whole-transcript miss, which matches a live stream: the transcript was mapped by the previous render.
    func testStreamedChunksOnLongTranscriptIncremental() {
        let transcript = makeTranscript(pairs: 500)
        let mapper = ChatEntryMapper()
        _ = mapper.entries(from: transcript)
        var count = 0
        measure { count = streamChunks(mapper: mapper, transcript: transcript, chunks: 20) }
        XCTAssertGreaterThan(count, 1000)
    }

    /// Cold open: nothing is cached, so the memo only adds bookkeeping. Guards against the memo costing a lot on first render.
    func testColdMapOfLongTranscriptIncremental() {
        let transcript = makeTranscript(pairs: 500)
        var count = 0
        measure { count = ChatEntryMapper().entries(from: transcript).count }
        XCTAssertGreaterThan(count, 1000)
    }

    private var hugeProse: String { String(repeating: "A long line of prose that keeps going and going.\n\n", count: 4_000) }

    /// Before: the regex scan the mapper ran on every chunk of a 200 KB message that has no html fence.
    func testHugeMessageHTMLFenceScannerOnly() {
        let huge = hugeProse
        var blocks = 1
        measure { for _ in 0..<10 { blocks = HTMLFenceScanner.htmlBlocks(in: huge).count } }
        XCTAssertEqual(blocks, 0)
    }

    /// After: the byte prefilter that now guards the scan. 10 repetitions, like the test above.
    func testHugeMessageHTMLFencePrefilter() {
        let huge = hugeProse
        var may = true
        measure { for _ in 0..<10 { may = HTMLFencePrefilter.mayContainHTMLFence(huge) } }
        XCTAssertFalse(may)
    }

    /// The decision `updateUIView` makes on each SwiftUI update, with the whole-array compare (before P2.2).
    func testRenderDecisionWithArrayCompare() {
        let transcript = makeTranscript(pairs: 500)
        let copy = deepCopy(transcript)
        var render = true
        measure {
            render = ChatTranscriptRenderDecision.shouldRender(hasRendered: true, revision: nil, lastRevision: nil, messages: transcript, lastMessages: copy)
        }
        XCTAssertFalse(render)
    }

    /// The same decision with a revision (after P2.2).
    func testRenderDecisionWithRevision() {
        let transcript = makeTranscript(pairs: 500)
        let copy = deepCopy(transcript)
        var render = true
        measure {
            render = ChatTranscriptRenderDecision.shouldRender(hasRendered: true, revision: 5, lastRevision: 5, messages: transcript, lastMessages: copy)
        }
        XCTAssertFalse(render)
    }

    /// A copy whose strings own new storage, so `==` cannot take the shared-buffer fast path (same helper as the older benchmark).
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
}
