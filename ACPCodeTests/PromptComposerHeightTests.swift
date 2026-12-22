#if canImport(UIKit)
import XCTest
import UIKit
@testable import ACPCode

final class PromptComposerHeightTests: XCTestCase {
    func testIOSHeightGrowsAndCapsAtSevenLines() {
        let font = UIFont.preferredFont(forTextStyle: .body)
        let inset = UITextView().textContainerInset
        let oneLine = PromptComposerTextFieldHeight.iOS(text: "one", width: 240, font: font, inset: inset)
        let sevenLines = PromptComposerTextFieldHeight.iOS(
            text: Array(repeating: "line", count: 7).joined(separator: "\n"),
            width: 240,
            font: font,
            inset: inset
        )
        let eightLines = PromptComposerTextFieldHeight.iOS(
            text: Array(repeating: "line", count: 8).joined(separator: "\n"),
            width: 240,
            font: font,
            inset: inset
        )

        XCTAssertGreaterThan(sevenLines, oneLine)
        XCTAssertEqual(sevenLines, eightLines, accuracy: 0.5)
        let maximumHeight = 7 * font.lineHeight + inset.top + inset.bottom
        XCTAssertLessThanOrEqual(eightLines, maximumHeight)
        XCTAssertGreaterThanOrEqual(eightLines, 36)
    }

    func testFallbackHeightCapsAtSevenLines() {
        let sevenLines = PromptComposerTextFieldHeight.fallback(
            text: Array(repeating: "line", count: 7).joined(separator: "\n"),
            width: 240
        )
        let eightLines = PromptComposerTextFieldHeight.fallback(
            text: Array(repeating: "line", count: 8).joined(separator: "\n"),
            width: 240
        )

        XCTAssertEqual(sevenLines, eightLines, accuracy: 0.5)
        XCTAssertLessThanOrEqual(eightLines, 7 * 22 + 14)
        XCTAssertGreaterThanOrEqual(eightLines, 36)
    }
}
#endif
