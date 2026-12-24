import SwiftUI
import XCTest
@testable import ACPCode

/// The drawer becomes a fixed column only at regular width, and tells its owner.
@MainActor
final class SlideOverDrawerPinTests: XCTestCase {
    private final class Result {
        var pinned = false
        var mainWidth: CGFloat = 0
    }

    private func host(width: CGFloat, sizeClass: UserInterfaceSizeClass) async throws -> Result {
        let result = Result()
        let view = SlideOverDrawer(
            isOpen: .constant(false),
            isPinned: Binding(get: { result.pinned }, set: { result.pinned = $0 })
        ) {
            Color.clear.onGeometryChange(for: CGFloat.self) { $0.size.width } action: { result.mainWidth = $0 }
        } drawer: {
            Color.clear
        }
        .environment(\.horizontalSizeClass, sizeClass)

        let window = UIWindow(frame: CGRect(x: 0, y: 0, width: width, height: 900))
        let controller = UIHostingController(rootView: view.ignoresSafeArea())
        window.rootViewController = controller
        window.isHidden = false
        controller.view.layoutIfNeeded()
        try await Task.sleep(for: .milliseconds(300))
        window.isHidden = true
        return result
    }

    func testAWideRegularWindowPinsTheColumnAndNarrowsTheMainArea() async throws {
        let result = try await host(width: 1024, sizeClass: .regular)
        XCTAssertTrue(result.pinned)
        XCTAssertEqual(result.mainWidth, 1024 - DrawerLayout.pinnedWidth, accuracy: 1)
    }

    func testACompactWindowKeepsTheDrawer() async throws {
        let result = try await host(width: 390, sizeClass: .compact)
        XCTAssertFalse(result.pinned)
        XCTAssertEqual(result.mainWidth, 390, accuracy: 1)
    }
}
