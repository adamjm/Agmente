#if canImport(UIKit)
import XCTest
import UIKit
@testable import ACPCode

final class ChatThoughtExpansionTests: XCTestCase {
    @MainActor
    func testStreamingThoughtStartsCollapsedAndCanToggleBothWays() {
        let list = HighPerformanceChatListView(frame: CGRect(x: 0, y: 0, width: 320, height: 480))
        let segment = AssistantSegment(kind: .thought, text: "A streaming thought")
        let message = ChatMessage(role: .assistant, content: "", isStreaming: true, segments: [segment])
        list.render(messages: [message], animated: false)

        let collapsedHeight = ThoughtRowView.collapsedHeight + HighPerformanceChatListView.rowInsets.bottom
        guard let row = waitForView(
            in: list,
            matching: { view in
                guard view is ThoughtRowView else { return false }
                return view.frame.height > 0
            }
        ) as? ThoughtRowView else {
            XCTFail("The thought row was not rendered")
            return
        }
        XCTAssertEqual(row.frame.height, collapsedHeight, accuracy: 1)

        guard let header = findView(in: row, matching: { view in
            (view as? UIButton)?.accessibilityLabel == "Thinking"
        }) as? UIButton else {
            XCTFail("The thought header button was not rendered")
            return
        }

        header.sendActions(for: .touchUpInside)
        let expanded = waitForView(in: list, matching: { view in
            guard let row = view as? ThoughtRowView else { return false }
            return row.frame.height > collapsedHeight
        })
        XCTAssertNotNil(expanded, "Tapping the header should expand the streaming thought")

        header.sendActions(for: .touchUpInside)
        let collapsedAgain = waitForView(in: list, matching: { view in
            guard let row = view as? ThoughtRowView else { return false }
            return row.frame.height <= collapsedHeight + 1
        })
        XCTAssertNotNil(collapsedAgain, "Tapping the header again should collapse the thought")
    }

    private func waitForView(in root: UIView, matching predicate: @escaping (UIView) -> Bool) -> UIView? {
        let appeared = expectation(description: "rendered view appears")
        var result: UIView?
        let timer = Timer.scheduledTimer(withTimeInterval: 0.05, repeats: true) { _ in
            result = self.findView(in: root, matching: predicate)
            if result != nil {
                appeared.fulfill()
            }
        }
        wait(for: [appeared], timeout: 2)
        timer.invalidate()
        return result
    }

    private func findView(in view: UIView, matching predicate: @escaping (UIView) -> Bool) -> UIView? {
        if predicate(view) { return view }
        for subview in view.subviews {
            if let match = findView(in: subview, matching: predicate) { return match }
        }
        return nil
    }
}
#endif
