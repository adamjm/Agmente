import XCTest

/// The simplified app against a real gateway: pair, a session with an approval, "Act without asking" for that session,
/// the gateway's own task list, one choice per tool, and a server used for tasks (T-145 to T-152).
///
/// Skipped unless `ACPCODE_UI_SIMPLIFY_DIR` names a folder shared with the harness that runs the gateway:
/// - the test writes `want-pair`; the harness runs `pair` and writes its code to `code`;
/// - the test writes the digits it sees to `digits`; the harness types yes only when `pair` shows the same;
/// - the test writes `face` before each Face ID prompt; the harness makes the simulator's face match.
/// The gateway must have Productivity on, and an MCP server "Fake tasks". The app must be freshly installed.
final class SimplifyEndToEndUITests: XCTestCase {
    private var dir = ""
    private let app = XCUIApplication()

    override func setUpWithError() throws {
        continueAfterFailure = false
        dir = ProcessInfo.processInfo.environment["ACPCODE_UI_SIMPLIFY_DIR"] ?? ""
        try XCTSkipIf(dir.isEmpty, "Set ACPCODE_UI_SIMPLIFY_DIR to run this test.")
    }

    @MainActor
    func test1Pair() throws {
        app.launch()
        dismissSystemPrompts()
        let start = app.buttons["emptyStateAddServerButton"]
        XCTAssertTrue(start.waitForExistence(timeout: 30))
        start.tap()
        let scan = app.buttons.matching(NSPredicate(format: "label == 'Scan code' AND identifier != 'emptyStateAddServerButton'")).firstMatch
        XCTAssertTrue(scan.waitForExistence(timeout: 10))
        scan.tap()
        let field = app.descendants(matching: .any)["PairingPasteField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 10))
        write("want-pair", "1")
        let code = try XCTUnwrap(read("code", within: 20), "the harness made no code")
        field.tap()
        field.typeText(code.trimmingCharacters(in: .whitespacesAndNewlines))
        app.buttons["PairingCheckButton"].tap()
        shot("s01_check")
        let go = app.buttons["PairingContinueButton"]
        if go.waitForExistence(timeout: 5) { go.tap() }
        let digits = app.staticTexts["PairingDigitsText"]
        XCTAssertTrue(digits.waitForExistence(timeout: 20), "no digits")
        shot("s02_digits")
        write("digits", digits.label.filter(\.isNumber))
        let done = app.buttons["PairingDoneButton"]
        XCTAssertTrue(done.waitForExistence(timeout: 20), "pairing did not finish")
        shot("s03_paired")
        done.tap()
        XCTAssertTrue(app.buttons["areaTab.projects"].waitForExistence(timeout: 30), "not connected after pairing")
        shot("s04_connected")
    }

    @MainActor
    func test2SessionAsksThenActsWithoutAsking() throws {
        launchConnected()
        app.buttons["areaTab.projects"].tap()
        let project = app.staticTexts["working_dir"].firstMatch
        XCTAssertTrue(project.waitForExistence(timeout: 15), "the project is not listed")
        project.tap()
        let new = app.buttons["projectNewSessionButton"].firstMatch
        XCTAssertTrue(new.waitForExistence(timeout: 10))
        shot("s05_project")
        new.tap()
        let create = app.buttons["gatewayCreateSession"]
        XCTAssertTrue(create.waitForExistence(timeout: 10))
        shot("s06_new_session")
        create.tap()
        XCTAssertTrue(create.waitForNonExistence(timeout: 20))
        send("[permission] first")
        let allow = app.buttons.matching(NSPredicate(format: "label BEGINSWITH[c] 'Allow'")).firstMatch
        XCTAssertTrue(allow.waitForExistence(timeout: 20), "no approval in the session")
        shot("s07_approval")
        allow.tap()
        XCTAssertTrue(text(containing: "echo: [permission] first").waitForExistence(timeout: 20), "the turn did not go on after Allow")
        shot("s08_allowed")

        app.buttons["More actions"].firstMatch.tap()
        let approval = app.buttons["Approval"].firstMatch
        XCTAssertTrue(approval.waitForExistence(timeout: 5), "the session menu has no Approval")
        approval.tap()
        let act = app.buttons["Act without asking"].firstMatch
        XCTAssertTrue(act.waitForExistence(timeout: 5))
        shot("s09_approval_menu")
        act.tap()
        Thread.sleep(forTimeInterval: 1)
        shot("s10_confirm")
        let confirm = app.buttons["Act without asking"].firstMatch
        XCTAssertTrue(confirm.waitForExistence(timeout: 5), "no question before it is turned on")
        confirm.tap()
        XCTAssertTrue(app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS 'acts without asking'")).firstMatch
            .waitForExistence(timeout: 10), "the session does not say that it acts without asking")
        send("[permission] second")
        XCTAssertTrue(text(containing: "echo: [permission] second").waitForExistence(timeout: 20), "the session still waited")
        shot("s11_without_asking")
    }

    @MainActor
    func test3OwnTaskList() throws {
        launchConnected()
        openTasks()
        shot("s12_tasks_empty")
        addTask("Water the plants")
        let row = app.buttons["Mark Water the plants done"]
        XCTAssertTrue(row.waitForExistence(timeout: 15), "the task is not listed")
        shot("s13_added")
        row.tap()
        let undo = app.buttons["tasksUndo"]
        XCTAssertTrue(undo.waitForExistence(timeout: 15), "no undo after finishing a task")
        shot("s14_done")
        undo.tap()
        XCTAssertTrue(row.waitForExistence(timeout: 15), "undo did not open the task again")
        shot("s15_undone")
    }

    @MainActor
    func test4ToolChoicesAndSource() throws {
        launchConnected()
        openFakeServer()
        shot("s16_server")
        choose("list_tasks", "Allow")
        answerAllowQuestion(contains: "read")
        choose("complete_task", "Off")
        save()
        shot("s17_saved")
        choose("complete_task", "Ask")
        save()
        let use = app.buttons["sourceUse.tasks"]
        reach(use)
        use.tap()
        let confirm = app.buttons["sourceUseConfirm"]
        XCTAssertTrue(confirm.waitForExistence(timeout: 20), "no preview")
        XCTAssertTrue(text(containing: "Renew passport").waitForExistence(timeout: 5), "the preview shows no row")
        shot("s18_preview")
        write("face", "use")
        reach(confirm)
        confirm.tap()
        XCTAssertTrue(app.buttons["sourceStop.tasks"].waitForExistence(timeout: 25), "the server is not used for tasks")
        shot("s19_used")
        app.terminate()
        launchConnected()
        openTasks()
        XCTAssertTrue(app.staticTexts["Renew passport"].waitForExistence(timeout: 20), "the server's task is not listed")
        XCTAssertTrue(app.staticTexts["Water the plants"].exists, "the gateway's own task went away")
        shot("s20_both_lists")
    }

    // MARK: - Steps

    private func launchConnected() {
        app.launch()
        dismissSystemPrompts()
        XCTAssertTrue(app.buttons["areaTab.projects"].waitForExistence(timeout: 30), "not connected")
        let row = app.buttons["Settings and connections"].firstMatch
        if row.waitForExistence(timeout: 3), row.isHittable {
            app.coordinate(withNormalizedOffset: CGVector(dx: 0.95, dy: 0.5)).tap()
            Thread.sleep(forTimeInterval: 1)
        }
    }

    private func openTasks() {
        app.buttons["areaTab.productivity"].tap()
        Thread.sleep(forTimeInterval: 1)
        shot("s12a_today")
        openDrawer()
        shot("s12b_drawer")
        let tasks = app.buttons["productivityTasks"].firstMatch
        XCTAssertTrue(tasks.waitForExistence(timeout: 20), "no way to Tasks")
        tasks.tap()
        XCTAssertTrue(app.textFields["Add a task"].waitForExistence(timeout: 20), "a task cannot be added")
    }

    private func addTask(_ title: String) {
        let field = app.textFields["Add a task"]
        field.tap()
        field.typeText(title + "\n")
    }

    private func openFakeServer() {
        openDrawer()
        let row = app.buttons["Settings and connections"].firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 5))
        row.tap()
        let tools = app.descendants(matching: .any)["settingsTools"].firstMatch
        reach(tools)
        tools.tap()
        let server = app.staticTexts["Fake tasks"].firstMatch
        XCTAssertTrue(server.waitForExistence(timeout: 15), "the server is not listed")
        shot("s16a_tools")
        server.tap()
        let choice = app.descendants(matching: .any)["toolChoice.list_tasks"].firstMatch
        if !choice.waitForExistence(timeout: 5) { // a server added on the Mac lists its tools when it is tested
            let test = app.buttons["mcpAdminTest"]
            reach(test)
            test.tap()
        }
        XCTAssertTrue(choice.waitForExistence(timeout: 20), "the server shows no tools")
    }

    private func openDrawer() {
        let row = app.buttons["Settings and connections"].firstMatch
        if row.waitForExistence(timeout: 2), row.isHittable { return }
        let menu = app.buttons["drawerMenuButton"]
        if menu.exists { menu.tap() } else { app.navigationBars.buttons.element(boundBy: 0).tap() }
        Thread.sleep(forTimeInterval: 1)
    }

    private func choose(_ tool: String, _ word: String) {
        let menu = app.descendants(matching: .any)["toolChoice.\(tool)"].firstMatch
        reach(menu)
        menu.tap()
        let item = app.buttons[word].firstMatch
        XCTAssertTrue(item.waitForExistence(timeout: 5), "no \(word)")
        item.tap()
    }

    private func answerAllowQuestion(contains word: String) {
        let answer = app.buttons.matching(NSPredicate(format: "label CONTAINS[c] %@ AND NOT (label CONTAINS 'list_tasks')", word)).firstMatch
        XCTAssertTrue(answer.waitForExistence(timeout: 5), "Allow asks no question")
        shot("s16b_allow_question")
        answer.tap()
    }

    private func save() {
        let button = app.buttons["toolsSave"]
        XCTAssertTrue(button.waitForExistence(timeout: 5))
        write("face", "save")
        button.tap()
        XCTAssertTrue(button.waitForNonExistence(timeout: 20) || !button.isEnabled, "the choices were not saved")
    }

    private func send(_ words: String) {
        let box = app.textViews.firstMatch
        XCTAssertTrue(box.waitForExistence(timeout: 20), "no message box")
        box.tap()
        box.typeText(words)
        let button = app.buttons.matching(NSPredicate(format: "identifier CONTAINS[c] 'send' OR label ==[c] 'Send' OR label ==[c] 'Send message'")).firstMatch
        XCTAssertTrue(button.waitForExistence(timeout: 5), "no send button")
        button.tap()
    }

    private func text(containing words: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@ OR value CONTAINS %@", words, words)).firstMatch
    }

    private func reach(_ element: XCUIElement) {
        _ = element.waitForExistence(timeout: 10)
        for _ in 0..<6 where !(element.exists && element.isHittable) { app.swipeUp() }
        XCTAssertTrue(element.exists, "cannot reach \(element)")
    }

    private func dismissSystemPrompts() {
        for label in ["Not Now", "Don\u{2019}t Allow"] where app.buttons[label].waitForExistence(timeout: 2) { app.buttons[label].tap() }
    }

    // MARK: - The harness

    private func write(_ name: String, _ text: String) {
        try? text.write(toFile: "\(dir)/\(name)", atomically: true, encoding: .utf8)
    }

    private func read(_ name: String, within seconds: TimeInterval) -> String? {
        let deadline = Date().addingTimeInterval(seconds)
        while Date() < deadline {
            if let text = try? String(contentsOfFile: "\(dir)/\(name)", encoding: .utf8), !text.isEmpty { return text }
            Thread.sleep(forTimeInterval: 0.3)
        }
        return nil
    }

    private func shot(_ name: String) {
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: "\(dir)/\(name).png"))
    }
}
