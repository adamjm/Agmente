import UIKit
import XCTest
@testable import ACPCode

/// Row cost (performance plan, text-performance-next-steps): the tool row measures its labels once per payload and width,
/// and the mapper maps only the segments that changed.
final class RowCostTests: XCTestCase {
    // MARK: tool row measurement

    private func payload(output: String?, title: String = "Read: a.swift") -> ToolCallRowView.Payload {
        let tool = ToolCallDisplay(toolCallId: "tc1", title: title, kind: "read", status: "completed", output: output)
        let segment = AssistantSegment(kind: .toolCall, text: title, toolCall: tool)
        let entry = ChatEntry.toolCall(messageId: UUID(), segment: segment, isStreaming: false)
        return ToolCallRowView.Payload(entry: entry)
    }

    private func makeView(width: CGFloat = 375) -> ToolCallRowView {
        ToolCallRowView(frame: CGRect(x: 0, y: 0, width: width, height: 200))
    }

    private func configure(_ view: ToolCallRowView, _ payload: ToolCallRowView.Payload) {
        view.configure(
            payload: payload,
            onACPPermission: { _, _ in },
            onJSONRPCPermission: { _, _ in },
            onApprove: { _, _ in },
            onDecline: { _ in }
        )
    }

    /// The card is the first subview of the row container. Its height is what the list uses for the row.
    private func cardHeight(_ view: ToolCallRowView) -> CGFloat {
        view.rowContainer.subviews.first?.frame.height ?? -1
    }

    func testLayoutTwiceWithSamePayloadMeasuresOnce() {
        let view = makeView()
        let same = payload(output: "line one\nline two")

        configure(view, same)
        view.layoutIfNeeded()
        view.layoutIfNeeded()
        XCTAssertEqual(view.measureCount, 1)

        view.prepareForReuse()
        configure(view, same)
        view.layoutIfNeeded()
        XCTAssertEqual(view.measureCount, 1, "a reconfigure with an equal payload and width must not measure again")
    }

    func testChangedOutputMeasuresAgain() {
        let view = makeView()
        configure(view, payload(output: "first output"))
        view.layoutIfNeeded()
        XCTAssertEqual(view.measureCount, 1)

        configure(view, payload(output: "a second, different output"))
        view.layoutIfNeeded()
        XCTAssertEqual(view.measureCount, 2)
    }

    func testChangedTitleMeasuresAgain() {
        let view = makeView()
        configure(view, payload(output: "same", title: "Read: a.swift"))
        view.layoutIfNeeded()

        configure(view, payload(output: "same", title: "Read: b.swift"))
        view.layoutIfNeeded()
        XCTAssertEqual(view.measureCount, 2)
    }

    func testChangedWidthMeasuresAgain() {
        let view = makeView(width: 375)
        let same = payload(output: "line one\nline two")
        configure(view, same)
        view.layoutIfNeeded()
        XCTAssertEqual(view.measureCount, 1)

        view.frame = CGRect(x: 0, y: 0, width: 300, height: 200)
        view.layoutIfNeeded()
        XCTAssertEqual(view.measureCount, 2)
    }

    func testReusedHeightMatchesFreshMeasure() {
        let reused = makeView()
        configure(reused, payload(output: "old output that is quite a bit shorter"))
        reused.layoutIfNeeded()

        let next = payload(output: (0..<12).map { "line \($0) of a longer output" }.joined(separator: "\n"))
        reused.prepareForReuse()
        configure(reused, next)
        reused.layoutIfNeeded()

        let fresh = makeView()
        configure(fresh, next)
        fresh.layoutIfNeeded()

        XCTAssertEqual(cardHeight(reused), cardHeight(fresh), accuracy: 0.5)
    }

    func testPreviewEqualsTruncatedOutput() {
        let cases = [
            "",
            "short output",
            String(repeating: "x", count: 5_000),
            (0..<20).map { "line \($0)" }.joined(separator: "\n"),
            "é✓ unicode line\n" + String(repeating: "ü", count: 1_500),
            String(repeating: "a long line of tool output\n", count: 5_000), // over 64 KiB
        ]
        for output in cases {
            let expected = output.truncatedToolOutput(maxLines: 6, maxChars: 1_200)
            XCTAssertEqual(ToolOutputPreviewCache.shared.preview(for: output), expected)
            // A second call is served from the cache and must give the same text.
            XCTAssertEqual(ToolOutputPreviewCache.shared.preview(for: output), expected)
        }
    }

    // MARK: chat mapping

    func testStreamingMessageMapsOnlyChangedSegments() {
        let cache = ChatEntryMappingCache()
        let mapper = ChatEntryMapper(cache: cache)
        var message = ChatMessage(
            role: .assistant,
            content: "",
            isStreaming: true,
            segments: [
                AssistantSegment(kind: .message, text: "Hello **world**"),
                AssistantSegment(kind: .thought, text: "thinking it over"),
                AssistantSegment(
                    kind: .toolCall,
                    text: "Read: a.swift",
                    toolCall: ToolCallDisplay(toolCallId: "t1", title: "Read: a.swift", kind: "read", status: "completed", output: "ok")
                ),
                AssistantSegment(kind: .message, text: "Streaming tail"),
            ]
        )

        _ = mapper.entries(from: [message])
        XCTAssertEqual(cache.segmentMappingCount, 4, "the first map maps every content segment")

        // A streamed chunk changes only the last segment.
        message.segments[3].text += " more text"
        let before = cache.segmentMappingCount
        let incremental = mapper.entries(from: [message])
        XCTAssertEqual(cache.segmentMappingCount - before, 1, "only the changed segment is mapped again")

        let full = ChatEntryMapper(cache: nil).entries(from: [message])
        XCTAssertEqual(incremental, full)
        XCTAssertEqual(incremental.map(\.text), full.map(\.text))
        XCTAssertEqual(incremental.map(\.kind), full.map(\.kind))

        // No change at all: the whole message is a hit and nothing is mapped.
        let beforeHit = cache.segmentMappingCount
        XCTAssertEqual(mapper.entries(from: [message]), full)
        XCTAssertEqual(cache.segmentMappingCount, beforeHit)
    }

    func testStreamingFlagChangeMapsEverySegmentAgain() {
        let cache = ChatEntryMappingCache()
        let mapper = ChatEntryMapper(cache: cache)
        var message = ChatMessage(
            role: .assistant,
            content: "",
            isStreaming: true,
            segments: [
                AssistantSegment(kind: .thought, text: "thinking"),
                AssistantSegment(kind: .message, text: "answer"),
            ]
        )
        _ = mapper.entries(from: [message])

        // Thought rows carry the streaming flag, so they must be mapped again when it changes.
        message.isStreaming = false
        let before = cache.segmentMappingCount
        let incremental = mapper.entries(from: [message])
        XCTAssertEqual(cache.segmentMappingCount - before, 2)
        XCTAssertEqual(incremental, ChatEntryMapper(cache: nil).entries(from: [message]))
    }
}
