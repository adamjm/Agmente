import XCTest

/// A phone MCP entry that the gateway already has is marked and can be removed (D-163, FR-94).
///
/// Skipped unless `ACPCODE_UI_MCPCOPY_DIR` names a folder for the screenshots. The app must already be connected to a
/// gateway that has the same address, with an entry named "wxo docs" on the phone.
final class MCPPhoneCopyUITests: XCTestCase {
    @MainActor
    func testACopyIsMarkedAndRemoved() throws {
        continueAfterFailure = false
        guard let dir = ProcessInfo.processInfo.environment["ACPCODE_UI_MCPCOPY_DIR"], !dir.isEmpty else {
            throw XCTSkip("Set ACPCODE_UI_MCPCOPY_DIR to run this test.")
        }
        let app = XCUIApplication()
        app.launch()
        if app.buttons["Not Now"].waitForExistence(timeout: 5) { app.buttons["Not Now"].tap() }
        let settings = app.buttons["Settings and connections"].firstMatch
        if !settings.waitForExistence(timeout: 5) || !settings.isHittable { app.buttons["drawerMenuButton"].tap() }
        XCTAssertTrue(settings.waitForExistence(timeout: 5))
        settings.tap()
        let row = app.buttons["settingsMCPServers"]
        XCTAssertTrue(row.waitForExistence(timeout: 10), "no MCP servers row")
        for _ in 0..<4 where !row.isHittable { app.swipeUp() }
        row.tap()

        let remove = app.buttons["mcpPhoneCopyRemove.wxo docs"]
        XCTAssertTrue(remove.waitForExistence(timeout: 15), "the copy is not marked")
        for _ in 0..<4 where !remove.isHittable { app.swipeUp() }
        shot("m1_copy", dir)
        remove.tap()
        let confirm = app.buttons["Remove"].firstMatch
        XCTAssertTrue(confirm.waitForExistence(timeout: 5))
        Thread.sleep(forTimeInterval: 1)
        shot("m2_confirm", dir)
        confirm.tap()
        XCTAssertTrue(remove.waitForNonExistence(timeout: 5), "the copy stays")
        XCTAssertTrue(app.buttons["mcpAdminRow.wxo docs"].exists, "the gateway's own server went too")
        shot("m3_removed", dir)
    }

    private func shot(_ name: String, _ dir: String) {
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: "\(dir)/\(name).png"))
    }
}
