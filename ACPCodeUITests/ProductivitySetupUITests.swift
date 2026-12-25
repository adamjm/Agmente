import XCTest

/// The "Productivity is off" screen against a running gateway (PLAN 28.3, T-138).
///
/// Skipped unless `ACPCODE_UI_PRODUCTIVITY_DIR` names a folder. The app must already be connected to a gateway with
/// Productivity off (run `AddServerConnectUITests` first). After the off part the test writes `turn-on` in that folder
/// and waits for `turned-on`: whoever runs it turns Productivity on with `productivity setup` and restarts the gateway.
final class ProductivitySetupUITests: XCTestCase {
    override func setUpWithError() throws {
        continueAfterFailure = false
    }

    @MainActor
    func testOffScreenThenHiddenThenShownThenOn() throws {
        guard let dir = ProcessInfo.processInfo.environment["ACPCODE_UI_PRODUCTIVITY_DIR"], !dir.isEmpty else {
            throw XCTSkip("Set ACPCODE_UI_PRODUCTIVITY_DIR to run this test.")
        }
        let app = XCUIApplication()
        app.launch()

        // iOS may still offer to save the token as a password, and the drawer may be open over the tabs.
        if app.buttons["Not Now"].waitForExistence(timeout: 5) { app.buttons["Not Now"].tap() }
        closeDrawer(app)

        let tab = app.buttons["areaTab.productivity"]
        XCTAssertTrue(tab.waitForExistence(timeout: 30), "the tab does not show while Productivity is off")
        tab.tap()
        let title = app.staticTexts["productivitySetupTitle"]
        XCTAssertTrue(title.waitForExistence(timeout: 10), "the tab does not open the setup screen")
        shot("p1_off", dir)

        app.buttons["productivitySetupCopy"].tap()
        XCTAssertTrue(app.buttons["Copied"].waitForExistence(timeout: 2), "Copy does not confirm")

        // Checking again reconnects. The person must stay on this screen while it does.
        app.buttons["productivitySetupCheck"].tap()
        XCTAssertTrue(app.staticTexts["productivitySetupStillOff"].waitForExistence(timeout: 20), "no answer after Check again")
        XCTAssertTrue(title.exists && tab.isSelected, "Check again left the setup screen")
        shot("p2_still_off", dir)

        app.buttons["productivitySetupHide"].tap()
        XCTAssertTrue(tab.waitForNonExistence(timeout: 5), "Hide this tab keeps the tab")
        XCTAssertTrue(app.buttons["areaTab.code"].isSelected, "hiding the tab does not go to Code")
        shot("p3_hidden", dir)

        openSettings(app)
        let row = app.buttons["settingsProductivity"]
        XCTAssertTrue(row.waitForExistence(timeout: 10), "Settings has no Productivity row")
        for _ in 0..<4 where !row.isHittable { app.swipeUp() }
        shot("p4_settings", dir)
        row.tap()
        let show = app.buttons["productivitySetupShow"]
        XCTAssertTrue(show.waitForExistence(timeout: 5), "Settings does not offer the tab again")
        for _ in 0..<4 where !show.isHittable { app.swipeUp() }
        show.tap()
        XCTAssertTrue(app.buttons["productivitySetupHide"].waitForExistence(timeout: 5), "Show the tab does nothing")
        shot("p5_settings_screen", dir)
        app.navigationBars["Productivity"].buttons.firstMatch.tap()
        let close = app.buttons["settingsCloseButton"]
        XCTAssertTrue(close.waitForExistence(timeout: 5), "back does not return to Settings")
        close.tap()
        closeDrawer(app)
        XCTAssertTrue(tab.waitForExistence(timeout: 10), "the tab does not come back")
        tab.tap()
        XCTAssertTrue(title.waitForExistence(timeout: 5))

        // Now it is turned on, and the gateway restarts.
        try "".write(toFile: "\(dir)/turn-on", atomically: true, encoding: .utf8)
        let deadline = Date().addingTimeInterval(60)
        while Date() < deadline, !FileManager.default.fileExists(atPath: "\(dir)/turned-on") {
            Thread.sleep(forTimeInterval: 0.5)
        }
        XCTAssertTrue(FileManager.default.fileExists(atPath: "\(dir)/turned-on"), "the gateway was not turned on in time")
        // The app reconnects by itself when the gateway is back, and Today shows with no tap. Check again is for a
        // person who does not wait.
        if !title.waitForNonExistence(timeout: 15) { app.buttons["productivitySetupCheck"].firstMatch.tap() }
        XCTAssertTrue(title.waitForNonExistence(timeout: 30), "the setup screen stays after Productivity is on")
        XCTAssertTrue(tab.waitForExistence(timeout: 10) && tab.isSelected, "the person was moved off Productivity")
        Thread.sleep(forTimeInterval: 2)
        shot("p6_on", dir)
    }

    /// The drawer covers the tabs while it is open: a tap beside it closes it.
    private func closeDrawer(_ app: XCUIApplication) {
        let row = app.buttons["Settings and connections"].firstMatch
        guard row.waitForExistence(timeout: 5), row.isHittable else { return }
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.95, dy: 0.5)).tap()
        Thread.sleep(forTimeInterval: 1)
    }

    private func openSettings(_ app: XCUIApplication) {
        let row = app.buttons["Settings and connections"].firstMatch
        if !row.waitForExistence(timeout: 2) || !row.isHittable {
            let menu = app.buttons["drawerMenuButton"]
            if menu.exists { menu.tap() } else { app.navigationBars.buttons.element(boundBy: 0).tap() }
        }
        XCTAssertTrue(row.waitForExistence(timeout: 5), "no Settings row in the drawer")
        row.tap()
    }

    private func shot(_ name: String, _ dir: String) {
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: "\(dir)/\(name).png"))
    }
}
