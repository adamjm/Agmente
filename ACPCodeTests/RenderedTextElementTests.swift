#if canImport(UIKit)
import Testing
import UIKit
@testable import ACPCode

@MainActor
struct RenderedTextElementTests {
    @Test func theLabelIsTheTextOfTheMoment() {
        let card = UIView(), view = UIView()
        var text: String? = "First"
        let element = RenderedTextElement(container: card, textView: view) { text }
        #expect(element.isAccessibilityElement)
        #expect(element.accessibilityLabel == "First")
        text = "\u{FFFC} Second\n"
        #expect(element.accessibilityLabel == "Second")
        text = "\u{FFFC}\n"
        #expect(element.accessibilityLabel == nil)
    }

    @Test func aReplyRowOffersItsTextAndCopy() throws {
        let row = MarkdownRowView(style: .assistant)
        let element = try #require(Self.element(in: row))
        #expect(element.accessibilityCustomActions?.map(\.name) == [MessageCopy.accessibilityActionName])
    }

    @Test func aThoughtRowOffersItsText() {
        #expect(Self.element(in: ThoughtRowView(frame: .zero)) != nil)
    }

    private static func element(in view: UIView) -> RenderedTextElement? {
        if let found = view.accessibilityElements?.compactMap({ $0 as? RenderedTextElement }).first { return found }
        return view.subviews.lazy.compactMap { element(in: $0) }.first
    }
}
#endif
