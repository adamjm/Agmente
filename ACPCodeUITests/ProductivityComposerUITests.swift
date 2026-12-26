import XCTest

/// Return in Today's text box starts a session with the text and opens it (plan 6.1).
///
/// Skipped unless `ACPCODE_UI_COMPOSER_DIR` names a folder for the screenshots. The app must already be connected to a
/// gateway with Productivity on and no task server mapped (run `AddServerConnectUITests` first).
final class ProductivityComposerUITests: XCTestCase {
    override func setUpWithError() throws {
        continueAfterFailure = false
    }

    @MainActor
    func testReturnStartsASessionWithTheTextAndOpensIt() throws {
        guard let dir = ProcessInfo.processInfo.environment["ACPCODE_UI_COMPOSER_DIR"], !dir.isEmpty else {
            throw XCTSkip("Set ACPCODE_UI_COMPOSER_DIR to run this test.")
        }
        let app = XCUIApplication()
        app.launch()
        if app.buttons["Not Now"].waitForExistence(timeout: 5) { app.buttons["Not Now"].tap() }
        let row = app.buttons["Settings and connections"].firstMatch
        if row.waitForExistence(timeout: 5), row.isHittable {
            app.coordinate(withNormalizedOffset: CGVector(dx: 0.95, dy: 0.5)).tap()
            Thread.sleep(forTimeInterval: 1)
        }

        let tab = app.buttons["areaTab.productivity"]
        XCTAssertTrue(tab.waitForExistence(timeout: 30), "no Productivity tab")
        tab.tap()
        let field = app.textFields["Ask the assistant"]
        XCTAssertTrue(field.waitForExistence(timeout: 15), "the box offers a task although none can be added")
        shot("c1_today", dir)

        app.buttons["Upcoming"].firstMatch.tap()
        XCTAssertTrue(app.textFields["Ask about the next days"].waitForExistence(timeout: 10))
        XCTAssertEqual(app.textFields.count, 1, "Upcoming draws a second text box")
        shot("c2_upcoming", dir)
        app.buttons["Today"].firstMatch.tap()

        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.tap()
        field.typeText("wxo release notes")
        XCTAssertFalse(app.buttons["Add as task"].exists, "a task is offered although none can be added")
        field.typeText("\n")

        let sent = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", "wxo release notes"))
        XCTAssertTrue(field.waitForNonExistence(timeout: 30), "Return did not leave Today")
        XCTAssertTrue(sent.firstMatch.waitForExistence(timeout: 20), "the session does not show the text")
        Thread.sleep(forTimeInterval: 2)
        shot("c3_session", dir)
        XCTAssertTrue(tab.exists && tab.isSelected, "the session opened in another area")
    }

    private func shot(_ name: String, _ dir: String) {
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: "\(dir)/\(name).png"))
    }
}
