import XCTest
@testable import ACPCode

/// The Code root's states (PLAN 16.3): empty, offline and list (D-156).
final class CodeSessionsViewTests: XCTestCase {
    func testConnectedWithNoSessionsShowsTheEmptyState() {
        let presentation = CodeSessionsPresentation.make(isConnected: true, sessionCount: 0)
        XCTAssertEqual(presentation.content, .empty)
        XCTAssertFalse(presentation.showsOfflineNote)
    }

    func testOfflineWithNoCopyShowsTheOfflineState() {
        let presentation = CodeSessionsPresentation.make(isConnected: false, sessionCount: 0)
        XCTAssertEqual(presentation.content, .offline)
        XCTAssertFalse(presentation.showsOfflineNote)
    }

    func testConnectedWithSessionsShowsTheList() {
        let presentation = CodeSessionsPresentation.make(isConnected: true, sessionCount: 4)
        XCTAssertEqual(presentation.content, .list)
        XCTAssertFalse(presentation.showsOfflineNote)
    }

    func testOfflineWithSessionsShowsTheListWithANote() {
        let presentation = CodeSessionsPresentation.make(isConnected: false, sessionCount: 2)
        XCTAssertEqual(presentation.content, .list)
        XCTAssertTrue(presentation.showsOfflineNote, "cached sessions are shown with a note that the gateway is not reached")
    }

    func testBeforeTheFirstListItSaysLoadingNotEmpty() {
        let presentation = CodeSessionsPresentation.make(isConnected: true, sessionCount: 0, hasLoaded: false)
        XCTAssertEqual(presentation.content, .loading)
    }
}
