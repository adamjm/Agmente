import Foundation
import Testing
import MarkdownView
@testable import ACPCode

/// Text-performance-plan P3.1: the cut of very long markdown, and the expand state.
struct LongMessageCutTests {
    private func paragraphs(count: Int, width: Int) -> String {
        (0..<count).map { _ in String(repeating: "word ", count: width / 5) }.joined(separator: "\n\n")
    }

    @Test func textAtExactlyTheLimitIsNotCut() {
        let text = String(repeating: "a", count: 100)
        let result = LongMessageCut.cut(text, limit: 100)
        #expect(result.isTruncated == false)
        #expect(result.text == text)
    }

    @Test func textOneOverTheLimitIsCut() {
        let text = String(repeating: "a", count: 101)
        let result = LongMessageCut.cut(text, limit: 100)
        #expect(result.isTruncated)
        #expect(result.text.utf16.count <= 100)
    }

    @Test func limitIsCountedInUTF16UnitsNotCharacters() {
        // 60 emoji are 60 characters but 120 UTF-16 units: over a limit of 100.
        let text = String(repeating: "\u{1F600}", count: 60)
        #expect(LongMessageCut.exceeds(text, limit: 100))
        #expect(LongMessageCut.exceeds(text, limit: 120) == false)
    }

    @Test func cutNeverSplitsASurrogatePair() {
        // Limit 100 falls between the two UTF-16 units of the emoji that starts at unit 99.
        let text = String(repeating: "a", count: 99) + "\u{1F600}" + String(repeating: "b", count: 50)
        let result = LongMessageCut.cut(text, limit: 100)
        #expect(result.isTruncated)
        #expect(result.text == String(repeating: "a", count: 99))
        #expect(result.text.utf16.count <= 100)
    }

    @Test func cutNeverSplitsAnEmojiSequence() {
        // A family emoji is one Character of 11 UTF-16 units. A cut inside it must back up to its start.
        let family = "\u{1F468}\u{200D}\u{1F469}\u{200D}\u{1F467}\u{200D}\u{1F466}"
        let text = String(repeating: "a", count: 95) + family + String(repeating: "b", count: 50)
        let result = LongMessageCut.cut(text, limit: 100)
        #expect(result.text == String(repeating: "a", count: 95))
    }

    @Test func cutPrefersAParagraphBreak() {
        let text = String(repeating: "a", count: 40) + "\n\n" + String(repeating: "b", count: 40) + " tail " + String(repeating: "c", count: 200)
        let result = LongMessageCut.cut(text, limit: 100)
        #expect(result.isTruncated)
        #expect(result.text == String(repeating: "a", count: 40))
    }

    @Test func cutFallsBackToALineBreakThenToTheLimit() {
        let withLine = String(repeating: "a", count: 40) + "\n" + String(repeating: "b", count: 200)
        #expect(LongMessageCut.cut(withLine, limit: 100).text == String(repeating: "a", count: 40))

        let noBreak = String(repeating: "a", count: 300)
        #expect(LongMessageCut.cut(noBreak, limit: 100).text == String(repeating: "a", count: 100))
    }

    @Test func cutDropsTrailingWhitespace() {
        let text = String(repeating: "a", count: 90) + String(repeating: " ", count: 20) + "tail"
        let result = LongMessageCut.cut(text, limit: 100)
        #expect(result.text == String(repeating: "a", count: 90))
    }

    @Test func openBacktickFenceIsClosedInThePrefix() {
        let code = (0..<100).map { "let x\($0) = \($0)" }.joined(separator: "\n")
        // No blank line inside the lookback, so the cut lands inside the code block.
        let text = "Intro\n```swift\n" + code + "\n```\n\nafter"
        let result = LongMessageCut.cut(text, limit: 200)
        #expect(result.isTruncated)
        #expect(result.text.hasSuffix("\n```"))
        #expect(LongMessageCut.openFence(in: result.text) == nil)
    }

    @Test func openTildeAndLongFencesAreClosedWithTheSameMarker() {
        let tilde = "~~~\n" + String(repeating: "x\n", count: 200)
        let cutTilde = LongMessageCut.cut(tilde, limit: 100)
        #expect(cutTilde.text.hasSuffix("\n~~~"))
        #expect(LongMessageCut.openFence(in: cutTilde.text) == nil)

        let long = "````\n" + String(repeating: "x\n", count: 200)
        let cutLong = LongMessageCut.cut(long, limit: 100)
        #expect(cutLong.text.hasSuffix("\n````"))
        #expect(LongMessageCut.openFence(in: cutLong.text) == nil)
    }

    @Test func aClosedFenceIsLeftAlone() {
        let text = "```\ncode\n```\n\n" + paragraphs(count: 20, width: 100)
        let result = LongMessageCut.cut(text, limit: 300)
        #expect(result.isTruncated)
        #expect(LongMessageCut.openFence(in: result.text) == nil)
        #expect(result.text.hasPrefix("```\ncode\n```"))
        #expect(result.text.hasSuffix("```") == false)
    }

    @Test func inlineBackticksAreNotAFence() {
        #expect(LongMessageCut.openFence(in: "text ``` not a fence\nmore") == nil)
        #expect(LongMessageCut.openFence(in: "```swift\ncode") != nil)
        // A backtick fence's info string cannot hold a backtick, so this line opens nothing.
        #expect(LongMessageCut.openFence(in: "```a`b\ncode") == nil)
    }

    @Test func aLimitOfZeroMeansNoLimit() {
        let text = String(repeating: "a", count: 1_000)
        #expect(LongMessageCut.exceeds(text, limit: 0) == false)
        #expect(LongMessageCut.cut(text, limit: 0).text == text)
    }

    // MARK: Expand state

    @Test func expandStateIsPerEntryIdAndSticks() {
        let policy = LongMessagePolicy(limit: 100)
        let long = String(repeating: "a", count: 500)

        #expect(policy.isTruncated(id: "e1", text: long))
        #expect(policy.expand("e1"))
        #expect(policy.expand("e1") == false)
        #expect(policy.isTruncated(id: "e1", text: long) == false)
        #expect(policy.isExpandedLong(id: "e1", text: long))
        #expect(policy.displayText(id: "e1", text: long) == long)

        // Another entry is unaffected.
        #expect(policy.isTruncated(id: "e2", text: long))
        #expect(policy.displayText(id: "e2", text: long).utf16.count <= 100)
    }

    @Test func shortTextIsNeverTruncatedOrMarkedExpandedLong() {
        let policy = LongMessagePolicy(limit: 100)
        #expect(policy.isTruncated(id: "e1", text: "short") == false)
        policy.expand("e1")
        #expect(policy.isExpandedLong(id: "e1", text: "short") == false)
    }

    @Test func expandStateIsPrunedForRemovedIds() {
        let policy = LongMessagePolicy(limit: 100)
        policy.expand("keep")
        policy.expand("gone")
        policy.prune(keeping: ["keep"])
        #expect(policy.isExpanded("keep"))
        #expect(policy.isExpanded("gone") == false)
        #expect(policy.expandedCount == 1)
    }

    @Test func changingTheLimitChangesWhatIsTruncated() {
        let policy = LongMessagePolicy(limit: 100)
        let text = String(repeating: "a", count: 500)
        #expect(policy.isTruncated(id: "e", text: text))
        policy.limit = 1_000
        #expect(policy.isTruncated(id: "e", text: text) == false)
    }

    // MARK: The package cache applies the cut

    @Test func packageCacheParsesTheCutPrefixUntilExpandedAndThemeChangeKeepsExpansion() {
        let policy = LongMessagePolicy(limit: 200)
        let cache = ChatMarkdownPackageCache(longMessages: policy)
        let text = paragraphs(count: 20, width: 100) // 20 paragraphs, ~2,000 characters
        let entry = ChatEntry.assistantMarkdown(messageId: UUID(), segmentId: UUID(), text: text)
        let theme = MarkdownTheme.default

        let cut = cache.package(for: entry, theme: theme, themeVersion: 0)
        #expect(cut.blocks.count < 20)

        policy.expand(entry.id)
        let full = cache.package(for: entry, theme: theme, themeVersion: 0)
        #expect(full.blocks.count == 20)

        // A theme change re-parses, and the entry stays expanded.
        let afterTheme = cache.package(for: entry, theme: theme, themeVersion: 1)
        #expect(afterTheme.blocks.count == 20)
        #expect(policy.isExpanded(entry.id))
    }

    @Test func packageCacheKeepsTheFullTextWithoutAPolicy() {
        let cache = ChatMarkdownPackageCache()
        let text = paragraphs(count: 20, width: 100)
        let entry = ChatEntry.assistantMarkdown(messageId: UUID(), segmentId: UUID(), text: text)
        #expect(cache.package(for: entry, theme: .default, themeVersion: 0).blocks.count == 20)
    }

    @Test func theModelTextIsNotChanged() {
        let policy = LongMessagePolicy(limit: 100)
        let text = String(repeating: "a", count: 500)
        let entry = ChatEntry.assistantMarkdown(messageId: UUID(), segmentId: UUID(), text: text)
        _ = policy.displayText(id: entry.id, text: entry.text)
        #expect(entry.text == text)
    }
}
