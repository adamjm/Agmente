import Foundation
import MarkdownParser
import MarkdownView
import UIKit
import XCTest
@testable import ACPCode

/// N3 item 1 of docs/design/text-performance-next-steps.md: is measuring a `MarkdownTextView` off the main thread safe?
///
/// Run with the Thread Sanitizer and the Main Thread Checker on:
/// `xcodebuild test -enableThreadSanitizer YES -only-testing:ACPCodeTests/LitextOffMainTests ...`
///
/// `MarkdownTextView.boundingSize(for:)` sets `textView.preferredMaxLayoutWidth` and then reads
/// `textView.intrinsicContentSize`. The setter calls `invalidateTextLayout()`, which calls the UIKit methods
/// `setNeedsLayout()` and `invalidateIntrinsicContentSize()`. The getter reads only CoreText
/// (`CTFramesetterSuggestFrameSizeWithConstraints`). So a call that CHANGES the width touches UIKit, and a call that
/// repeats the current width does not.
final class LitextOffMainTests: XCTestCase {
    private let body = (0..<12).map { index in
        "Paragraph \(index) of a reply with **bold**, `code`, and a [link](https://example.com). "
            + String(repeating: "Some text that fills a line. ", count: 8)
    }.joined(separator: "\n\n") + "\n\n```swift\nlet x = 1\nprint(x)\n```\n\n- one\n- two\n- three\n"

    /// A view as `HighPerformanceChatListView` makes its sizing view: built and filled on the main thread.
    @MainActor
    private func makeSizingView() -> MarkdownTextView {
        let theme = ForkMarkdownTheme.make()
        let view = MarkdownTextView()
        view.theme = theme
        let package = MarkdownTextView.PreprocessedContent(parserResult: MarkdownParser().parse(body), theme: theme)
        view.setMarkdownManually(package)
        return view
    }

    /// Runs `work` on a global background queue and waits for it. The caller (the test) stays on the main thread.
    private func onBackground(_ work: @escaping () -> Void) {
        let done = expectation(description: "background work")
        DispatchQueue.global(qos: .userInitiated).async {
            XCTAssertFalse(Thread.isMainThread)
            work()
            done.fulfill()
        }
        wait(for: [done], timeout: 30)
    }

    /// Case A: the width was set on the main thread first. The background call repeats it, so it only reads.
    @MainActor
    func testIntrinsicContentSizeAtUnchangedWidthFromBackground() {
        let view = makeSizingView()
        let width: CGFloat = 320
        let mainSize = view.boundingSize(for: width)
        XCTAssertGreaterThan(mainSize.height, 0)

        var backgroundSize: CGSize = .zero
        onBackground {
            backgroundSize = view.textView.intrinsicContentSize
        }
        XCTAssertEqual(backgroundSize, mainSize)
    }

    /// Case B: many background threads read the same unchanged-width view at once (a data race would show in TSan).
    @MainActor
    func testConcurrentIntrinsicContentSizeAtUnchangedWidth() {
        let view = makeSizingView()
        let mainSize = view.boundingSize(for: 320)

        let done = expectation(description: "concurrent reads")
        let lock = NSLock()
        var sizes: [CGSize] = []
        let group = DispatchGroup()
        for _ in 0..<8 {
            group.enter()
            DispatchQueue.global(qos: .userInitiated).async {
                for _ in 0..<50 {
                    let size = view.textView.intrinsicContentSize
                    lock.lock()
                    sizes.append(size)
                    lock.unlock()
                }
                group.leave()
            }
        }
        group.notify(queue: .main) { done.fulfill() }
        wait(for: [done], timeout: 60)
        XCTAssertEqual(sizes.count, 400)
        XCTAssertTrue(sizes.allSatisfy { $0 == mainSize })
    }

    /// Case C: `boundingSize(for:)` itself, at a width that differs from the last one. This is what the list view
    /// calls for every row. The setter inside it calls UIKit, so the Main Thread Checker is expected to report it.
    @MainActor
    func testBoundingSizeAtNewWidthFromBackground() {
        let view = makeSizingView()
        _ = view.boundingSize(for: 320)

        var backgroundSize: CGSize = .zero
        onBackground {
            backgroundSize = view.boundingSize(for: 280)
        }
        XCTAssertGreaterThan(backgroundSize.height, 0)
    }
}
