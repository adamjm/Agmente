import Foundation
import ACP
import ACPClient
import UIKit
import XCTest
@testable import ACPCode

/// P2.3 of docs/design/text-performance-plan.md: the incremental `ChatEntryMapper` must produce exactly the entries a
/// full map produces, and `HTMLFencePrefilter` must never hide a block `HTMLFenceScanner` would find.
final class ChatEntryMapperIncrementalTests: XCTestCase {
    // MARK: strict equality

    /// `ChatEntry ==` compares only id and contentHash. This compares every field.
    ///
    /// Two things are random in the reference mapping itself, so they cannot be compared bit for bit:
    /// - An html block's `ForkMediaItem` is created fresh (new UUID) on each map; its payload stands in for its id.
    /// - An assistant message with no `segments` is parsed from `content`, and the mapper builds new `AssistantSegment`
    ///   values for it on every call, each with a new UUID. So today the entry ids, segment ids and tool-call hashes of
    ///   such a message change on every map. For those messages the segment UUID is masked, and everything else is compared.
    ///   (With the memo these ids are stable between renders, which is not a regression: see the D-entry in the report.)
    private func differences(_ lhs: [ChatEntry], _ rhs: [ChatEntry], legacyMessageIds: Set<UUID>) -> [String] {
        guard lhs.count == rhs.count else { return ["count \(lhs.count) != \(rhs.count)"] }
        let uuid = try! NSRegularExpression(pattern: "[0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}")
        func masked(_ id: String) -> String {
            // Entry ids are "message.<message uuid>.<kind>[.<segment uuid>[.<n>]]": mask every uuid after the first.
            let ns = id as NSString
            let matches = uuid.matches(in: id, range: NSRange(location: 0, length: ns.length))
            var out = id
            for match in matches.dropFirst().reversed() {
                out = (out as NSString).replacingCharacters(in: match.range, with: "SEG")
            }
            return out
        }
        var result: [String] = []
        for (index, pair) in zip(lhs, rhs).enumerated() {
            let (a, b) = pair
            let legacy = legacyMessageIds.contains(a.messageId)
            func check(_ ok: Bool, _ what: String) { if !ok { result.append("#\(index) \(a.id): \(what)") } }
            check(legacy ? masked(a.id) == masked(b.id) : a.id == b.id, "id")
            check(a.kind == b.kind, "kind")
            check(a.text == b.text, "text")
            check(a.images.map(\.id) == b.images.map(\.id), "images")
            if legacy {
                check(a.segment?.kind == b.segment?.kind && a.segment?.text == b.segment?.text && a.segment?.toolCall == b.segment?.toolCall, "segment")
            } else {
                check(a.segment == b.segment, "segment")
            }
            check(a.fileChanges == b.fileChanges, "fileChanges")
            check(a.isStreaming == b.isStreaming, "isStreaming")
            check(a.messageId == b.messageId, "messageId")
            if case .html(let x)? = a.media?.content, case .html(let y)? = b.media?.content {
                check(x == y, "html payload")
            } else if legacy && a.kind == .toolCall {
                // The tool-call hash includes the random segment id.
            } else {
                check(a.media == b.media, "media")
                check(a.contentHash == b.contentHash, "contentHash")
            }
        }
        return result
    }

    private func assertSame(_ messages: [ChatMessage], mapper: ChatEntryMapper, _ context: String, file: StaticString = #filePath, line: UInt = #line) {
        let incremental = mapper.entries(from: messages)
        let full = ChatEntryMapper(cache: nil).entries(from: messages)
        let legacy = Set(messages.filter { $0.role == .assistant && $0.segments.isEmpty }.map(\.id))
        let diffs = differences(incremental, full, legacyMessageIds: legacy)
        XCTAssertTrue(diffs.isEmpty, "\(context): \(diffs.prefix(5))", file: file, line: line)
    }

    // MARK: generator

    private struct SeededRandom: RandomNumberGenerator {
        var state: UInt64
        mutating func next() -> UInt64 {
            state &+= 0x9E37_79B9_7F4A_7C15
            var z = state
            z = (z ^ (z >> 30)) &* 0xBF58_476D_1CE4_E5B9
            z = (z ^ (z >> 27)) &* 0x94D0_49BB_1331_11EB
            return z ^ (z >> 31)
        }
    }

    private static let snippets = [
        "Hello world. ", "  padded  ", "\n\n", "\n", "Tool call: [read] Sources/a.swift (completed)\n", "```swift\nlet x = 1\n```\n",
        "```html\n<p>hi</p>\n```\n", "```HTML\n<b>x</b>\n```", "``` htm\n<i>y</i>\n```\n", "```html5\n<u>z</u>\n```\n", "```html\n<p>open\n",
        "   ", "", "é–✓ ", "- item\n- item two\n",
    ]
    private static let toolKinds: [String?] = [nil, "read", "execute", "edit", "file.write", "apply-patch", "search", ""]
    private static let toolTitles = ["Read: a.swift", "Edit: Sources/b.swift", "Run: ls", "create: new.txt", "tool", ""]
    private static let statuses: [String?] = [nil, "pending", "completed", "awaiting_permission", "failed"]

    private func randomText(_ rng: inout SeededRandom) -> String {
        (0..<Int.random(in: 0...4, using: &rng)).map { _ in Self.snippets.randomElement(using: &rng)! }.joined()
    }

    private func randomToolCall(_ rng: inout SeededRandom) -> ToolCallDisplay {
        var tool = ToolCallDisplay(
            toolCallId: Bool.random(using: &rng) ? "tc\(Int.random(in: 0..<5, using: &rng))" : nil,
            title: Self.toolTitles.randomElement(using: &rng)!,
            kind: Self.toolKinds.randomElement(using: &rng)!,
            status: Self.statuses.randomElement(using: &rng)!,
            output: Bool.random(using: &rng) ? "+ added line\n- removed line\n" : nil
        )
        if Int.random(in: 0..<6, using: &rng) == 0 { tool.approvalReason = "needs approval" }
        return tool
    }

    private func randomSegment(_ rng: inout SeededRandom) -> AssistantSegment {
        switch Int.random(in: 0..<10, using: &rng) {
        case 0, 1, 2, 3: return AssistantSegment(kind: .message, text: randomText(&rng))
        case 4, 5: return AssistantSegment(kind: .thought, text: randomText(&rng))
        case 6: return AssistantSegment(kind: .plan, text: randomText(&rng))
        case 7:
            return AssistantSegment(kind: .message, text: "[image]", media: ForkMediaItem(content: .placeholder(title: "img", detail: "d")))
        default:
            let tool = randomToolCall(&rng)
            return AssistantSegment(kind: .toolCall, text: tool.title, toolCall: tool)
        }
    }

    private static func sampleImage() -> ChatImageData {
        let image = UIGraphicsImageRenderer(size: CGSize(width: 4, height: 4)).image { context in
            UIColor.red.setFill()
            context.fill(CGRect(x: 0, y: 0, width: 4, height: 4))
        }
        return ChatImageData(from: ImageAttachment(id: UUID(), image: image, mimeType: "image/png", base64Data: "AAAA", originalSize: 4))
    }

    private func randomMessage(_ rng: inout SeededRandom) -> ChatMessage {
        switch Int.random(in: 0..<6, using: &rng) {
        case 0:
            return ChatMessage(role: .user, content: randomText(&rng), isStreaming: false, images: Bool.random(using: &rng) ? [Self.sampleImage()] : [])
        case 1:
            return ChatMessage(role: .system, content: randomText(&rng), isStreaming: false, isError: Bool.random(using: &rng))
        case 2:
            // No segments: the mapper parses `content`, including "Tool call:" lines.
            return ChatMessage(role: .assistant, content: randomText(&rng), isStreaming: Bool.random(using: &rng))
        default:
            let segments = (0..<Int.random(in: 0...5, using: &rng)).map { _ in randomSegment(&rng) }
            return ChatMessage(role: .assistant, content: "", isStreaming: Bool.random(using: &rng), segments: segments)
        }
    }

    /// One random edit of the kinds the view model performs: in-place growth, new segments, streaming flips,
    /// tool updates, inserted, removed, replaced and reordered messages, and a whole new list.
    private func mutate(_ messages: inout [ChatMessage], _ rng: inout SeededRandom) {
        guard !messages.isEmpty else { messages.append(randomMessage(&rng)); return }
        let index = Int.random(in: 0..<messages.count, using: &rng)
        switch Int.random(in: 0..<12, using: &rng) {
        case 0: messages.append(randomMessage(&rng))
        case 1: messages.insert(randomMessage(&rng), at: index)
        case 2: messages.remove(at: index)
        case 3: messages[index].isStreaming.toggle()
        case 4: messages[index].content += randomText(&rng)
        case 5:
            if let last = messages[index].segments.indices.last {
                messages[index].segments[last].text += randomText(&rng)
            } else {
                messages[index].segments.append(randomSegment(&rng))
            }
        case 6: messages[index].segments.append(randomSegment(&rng))
        case 7:
            let segments = messages[index].segments
            if let tool = segments.indices.first(where: { segments[$0].kind == .toolCall }) {
                messages[index].segments[tool].toolCall?.status = Self.statuses.randomElement(using: &rng)!
                let output = (segments[tool].toolCall?.output ?? "") + "more\n"
                messages[index].segments[tool].toolCall?.output = output
            }
        case 8: messages[index].isError.toggle()
        case 9: messages.shuffle(using: &rng)
        case 10: messages[index] = randomMessage(&rng)
        default:
            // A rebuilt copy with equal content but fresh string storage, as a reload from storage produces.
            let copy = messages[index]
            var rebuilt = copy
            rebuilt.content = String(decoding: Array(copy.content.utf8), as: UTF8.self)
            messages[index] = rebuilt
        }
    }

    // MARK: golden tests

    func testIncrementalMatchesFullMappingOverRandomMutationSequences() {
        for seed in 0..<150 {
            var rng = SeededRandom(state: UInt64(seed) &* 7919 &+ 1)
            let mapper = ChatEntryMapper()
            var messages = (0..<Int.random(in: 0...8, using: &rng)).map { _ in randomMessage(&rng) }
            assertSame(messages, mapper: mapper, "seed \(seed) initial")
            for step in 0..<40 {
                mutate(&messages, &rng)
                assertSame(messages, mapper: mapper, "seed \(seed) step \(step)")
                if step % 7 == 0 {
                    // The same input twice in a row: the second call is all hits.
                    assertSame(messages, mapper: mapper, "seed \(seed) step \(step) repeat")
                }
            }
        }
    }

    func testStreamingGrowthMatchesFullMapping() {
        let mapper = ChatEntryMapper()
        var messages = [
            ChatMessage(role: .user, content: "go", isStreaming: false),
            ChatMessage(role: .assistant, content: "", isStreaming: true, segments: [AssistantSegment(kind: .message, text: "")]),
        ]
        let chunks = ["Here ", "is ", "a block:\n", "```html\n", "<p>hi</p>\n", "```\n", "done."]
        for chunk in chunks {
            messages[1].segments[0].text += chunk
            assertSame(messages, mapper: mapper, "after chunk \(chunk.debugDescription)")
        }
        messages[1].isStreaming = false
        assertSame(messages, mapper: mapper, "after finish")
    }

    func testLegacyContentMessagesAreRandomInTheReferenceAndStableWithTheMemo() {
        let message = ChatMessage(role: .assistant, content: "hello\nTool call: [read] a.swift (completed)\nbye", isStreaming: false)
        let reference = ChatEntryMapper(cache: nil)
        // Pins today's behaviour so the masking in `differences` stays honest: two plain maps disagree on ids.
        XCTAssertNotEqual(reference.entries(from: [message]).map(\.id), reference.entries(from: [message]).map(\.id))
        let mapper = ChatEntryMapper()
        XCTAssertEqual(mapper.entries(from: [message]).map(\.id), mapper.entries(from: [message]).map(\.id))
    }

    func testAnEqualRebuiltMessageStillMatches() {
        let mapper = ChatEntryMapper()
        let original = ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [AssistantSegment(kind: .message, text: "same text")])
        _ = mapper.entries(from: [original])
        assertSame([original], mapper: mapper, "same value")
    }

    func testAChangedMessageIsNeverServedFromTheMemo() {
        let mapper = ChatEntryMapper()
        var message = ChatMessage(role: .assistant, content: "", isStreaming: true, segments: [
            AssistantSegment(kind: .message, text: "a"),
            AssistantSegment(kind: .toolCall, text: "Run: ls", toolCall: ToolCallDisplay(toolCallId: "t", title: "Run: ls", kind: "execute", status: "pending")),
        ])
        var previousHashes: [Int] = mapper.entries(from: [message]).map(\.contentHash)

        func step(_ name: String, _ edit: (inout ChatMessage) -> Void) {
            edit(&message)
            let entries = mapper.entries(from: [message])
            XCTAssertNotEqual(entries.map(\.contentHash), previousHashes, "\(name): an edit must change at least one entry hash")
            previousHashes = entries.map(\.contentHash)
        }
        step("text grows") { $0.segments[0].text += "b" }
        step("status changes") { $0.segments[1].toolCall?.status = "completed" }
        step("output arrives") { $0.segments[1].toolCall?.output = "ok" }
        step("permission options") {
            let params: ACP.Value = .object(["options": .array([.object(["optionId": .string("allow"), "name": .string("Allow"), "kind": .string("allow_once")])])])
            $0.segments[1].toolCall?.permissionOptions = ACPPermissionRequestParser.parse(params: params)?.options
        }
        step("approval request") { $0.segments[1].toolCall?.approvalRequestId = .string("r1") }
        step("approval reason") { $0.segments[1].toolCall?.approvalReason = "why" }
        step("streaming ends") { $0.isStreaming = false }
    }

    func testMemoDropsMessagesThatLeftTheTranscript() {
        let cache = ChatEntryMappingCache()
        let mapper = ChatEntryMapper(cache: cache)
        let messages = (0..<10).map { ChatMessage(role: .user, content: "m\($0)", isStreaming: false) }
        _ = mapper.entries(from: messages)
        XCTAssertEqual(cache.count, 10)
        _ = mapper.entries(from: Array(messages.prefix(3)))
        XCTAssertEqual(cache.count, 3, "the memo must not outgrow the transcript")
        _ = mapper.entries(from: [])
        XCTAssertEqual(cache.count, 0)
    }

    func testUnchangedMessagesReuseTheirEntries() {
        let mapper = ChatEntryMapper()
        let messages = (0..<20).map { index in
            ChatMessage(role: .assistant, content: "", isStreaming: false, segments: [AssistantSegment(kind: .message, text: "m\(index)\n```html\n<p>\(index)</p>\n```")])
        }
        let first = mapper.entries(from: messages)
        let second = mapper.entries(from: messages)
        XCTAssertEqual(first.map(\.id), second.map(\.id))
        // The html block's media id is created on each map. A hit keeps it, which is why the render diff sees no change.
        XCTAssertEqual(first.compactMap { $0.media?.id }, second.compactMap { $0.media?.id })
        XCTAssertFalse(first.compactMap { $0.media?.id }.isEmpty)
    }

    func testMapperIsSafeToCallFromManyThreads() {
        let mapper = ChatEntryMapper()
        var rng = SeededRandom(state: 42)
        // Messages without segments get random segment ids on every plain map, so they cannot be compared by id.
        let messages = (0..<60).map { _ in randomMessage(&rng) }.filter { !($0.role == .assistant && $0.segments.isEmpty) }
        let expected = ChatEntryMapper(cache: nil).entries(from: messages)
        let done = expectation(description: "all threads finished")
        done.expectedFulfillmentCount = 8
        let failures = NSLock()
        var bad = 0
        for _ in 0..<8 {
            DispatchQueue.global().async {
                for _ in 0..<50 {
                    let entries = mapper.entries(from: messages)
                    if entries.map(\.id) != expected.map(\.id) { failures.lock(); bad += 1; failures.unlock() }
                }
                done.fulfill()
            }
        }
        wait(for: [done], timeout: 60)
        XCTAssertEqual(bad, 0)
    }

    // MARK: HTML fence prefilter

    func testPrefilterNeverRejectsATextTheScannerMatches() {
        var rng = SeededRandom(state: 99)
        let pieces = ["```", "`", "``", "html", "HTML", "Htm", "htm", "ht", "\n", " ", "\t", "   ", "x", "é", "<p>", "5", "ｈｔｍｌ", "```html\n<p>a</p>\n```"]
        var scannerMatches = 0
        for _ in 0..<20_000 {
            let text = (0..<Int.random(in: 0...14, using: &rng)).map { _ in pieces.randomElement(using: &rng)! }.joined()
            let blocks = HTMLFenceScanner.htmlBlocks(in: text)
            if !blocks.isEmpty {
                scannerMatches += 1
                XCTAssertTrue(HTMLFencePrefilter.mayContainHTMLFence(text), "prefilter hid a block in \(text.debugDescription)")
            }
        }
        XCTAssertGreaterThan(scannerMatches, 100, "the generator must produce real matches for this test to mean anything")
    }

    func testPrefilterExamples() {
        XCTAssertTrue(HTMLFencePrefilter.mayContainHTMLFence("a\n```html\n<p>\n```"))
        XCTAssertTrue(HTMLFencePrefilter.mayContainHTMLFence("```HTML\nx\n```"))
        XCTAssertTrue(HTMLFencePrefilter.mayContainHTMLFence("```  htm\nx\n```"))
        XCTAssertTrue(HTMLFencePrefilter.mayContainHTMLFence("```\thtml\nx\n```"))
        XCTAssertFalse(HTMLFencePrefilter.mayContainHTMLFence(""))
        XCTAssertFalse(HTMLFencePrefilter.mayContainHTMLFence("plain prose about html"))
        XCTAssertFalse(HTMLFencePrefilter.mayContainHTMLFence("```swift\nlet html = 1\n```"))
        XCTAssertFalse(HTMLFencePrefilter.mayContainHTMLFence("``html"))
        XCTAssertFalse(HTMLFencePrefilter.mayContainHTMLFence(String(repeating: "word ", count: 1000)))
    }
}
