import XCTest
@testable import ACPCode

/// The pure tab model of the bottom tab bar (D-156, PLAN 16.1, T-84). Paths are plain ints here; the app uses
/// its navigation destinations.
final class AreaTabsTests: XCTestCase {
    func testVisibleTabsDependOnTheWorkspace() {
        XCTAssertEqual(AreaTabs.visible(hasProductivity: false), [.code, .projects])
        XCTAssertEqual(AreaTabs.visible(hasProductivity: true), [.code, .projects, .productivity])
    }

    func testTitlesAndGlyphsAreFixed() {
        XCTAssertEqual(AreaTab.allCases.map(\.title), ["Code", "Projects", "Productivity"])
        XCTAssertEqual(AreaTab.productivity.glyph, "sun.max")
    }

    func testSelectingAnotherTabSavesThePathAndRestoresIt() {
        var model = AreaTabModel<Int>()
        let visible = AreaTabs.visible(hasProductivity: true)
        let toProjects = model.select(.projects, current: [1, 2], visible: visible)
        XCTAssertEqual(model.selected, .projects)
        XCTAssertEqual(toProjects, [])
        let back = model.select(.code, current: [7], visible: visible)
        XCTAssertEqual(model.selected, .code)
        XCTAssertEqual(back, [1, 2], "Code keeps the path it had when the person left it")
    }

    func testProductivityAlwaysOpensOnTodayAndForgetsItsPath() {
        var model = AreaTabModel<Int>()
        let visible = AreaTabs.visible(hasProductivity: true)
        _ = model.select(.productivity, current: [], visible: visible)
        _ = model.select(.code, current: [9], visible: visible)
        let again = model.select(.productivity, current: [], visible: visible)
        XCTAssertEqual(again, [], "Productivity opens on Today, so no saved path is shown")
    }

    func testReselectingTheCurrentTabReturnsToItsRoot() {
        var model = AreaTabModel<Int>()
        let visible = AreaTabs.visible(hasProductivity: false)
        let root = model.select(.code, current: [4, 5], visible: visible)
        XCTAssertEqual(model.selected, .code)
        XCTAssertEqual(root, [])
    }

    func testAHiddenTabIsIgnored() {
        var model = AreaTabModel<Int>()
        let shown = model.select(.productivity, current: [3], visible: AreaTabs.visible(hasProductivity: false))
        XCTAssertEqual(model.selected, .code)
        XCTAssertEqual(shown, [3])
    }

    func testAnEffectiveTabFallsBackToCodeWhenTheSelectedOneIsHidden() {
        var model = AreaTabModel<Int>()
        _ = model.select(.productivity, current: [], visible: AreaTabs.visible(hasProductivity: true))
        XCTAssertEqual(model.effective(visible: AreaTabs.visible(hasProductivity: false)), .code)
        XCTAssertEqual(model.effective(visible: AreaTabs.visible(hasProductivity: true)), .productivity)
    }

    func testResetReturnsToCodeAndForgetsPaths() {
        var model = AreaTabModel<Int>()
        let visible = AreaTabs.visible(hasProductivity: true)
        _ = model.select(.projects, current: [6], visible: visible)
        model.reset()
        XCTAssertEqual(model.selected, .code)
        XCTAssertEqual(model.select(.code, current: [], visible: visible), [], "nothing saved survives a reset")
    }

    func testAWorkspaceSessionBelongsToProductivity() {
        XCTAssertEqual(AreaTabs.owner(isWorkspaceSession: true), .productivity)
        XCTAssertEqual(AreaTabs.owner(isWorkspaceSession: false), .code)
    }

    func testAccessibilityLabelNamesWaitingItems() {
        XCTAssertEqual(AreaTabs.accessibilityLabel(.code, waiting: 0), "Code")
        XCTAssertEqual(AreaTabs.accessibilityLabel(.productivity, waiting: 3), "Productivity, 3 waiting")
    }

    // MARK: - Session changes (T-84)

    private let all = AreaTabs.visible(hasProductivity: true)

    private func change(
        _ model: inout AreaTabModel<Int>, current: [Int], old: Int? = nil, new: Int?,
        owner: AreaTab = .code, started: Bool = false
    ) -> [Int]? {
        model.sessionChanged(current: current, old: old, new: new, owner: owner, startedByPerson: started,
                             visible: all, keeping: { $0 >= 500 && $0 < 900 })
    }

    private func model(on tab: AreaTab) -> AreaTabModel<Int> {
        var model = AreaTabModel<Int>()
        _ = model.select(tab, current: [], visible: all)
        return model
    }

    func testARestoreFillsAnEmptyCodeRoot() {
        var tabs = model(on: .code)
        XCTAssertEqual(change(&tabs, current: [], new: 1), [1])
    }

    func testAReconnectNeverPullsThePersonOutOfAnotherTab() {
        var projects = model(on: .projects)
        XCTAssertNil(change(&projects, current: [], new: 1), "the Projects root stays")
        XCTAssertNil(change(&projects, current: [500], new: 1), "a project screen stays")
        XCTAssertEqual(projects.selected, .projects)
        XCTAssertEqual(projects.select(.code, current: [], visible: all), [1], "Code shows it next time")

        var today = model(on: .productivity)
        XCTAssertNil(change(&today, current: [], new: 1))
        XCTAssertNil(change(&today, current: [], new: 901, owner: .productivity), "Today stays")
        XCTAssertEqual(today.selected, .productivity)
    }

    func testAChangeElsewhereDoesNotReplaceWhatCodeWasShowing() {
        var tabs = model(on: .code)
        _ = tabs.select(.projects, current: [2], visible: all)
        XCTAssertNil(change(&tabs, current: [500], old: 3, new: 4))
        XCTAssertEqual(tabs.select(.code, current: [500], visible: all), [2])
    }

    func testReturningToATabDoesNotRewriteTheOtherTabsSession() {
        var tabs = model(on: .code)
        _ = tabs.select(.projects, current: [1], visible: all)
        let code = tabs.select(.code, current: [500, 2], visible: all)
        // The destination reopens session 1, so the active session goes from 2 back to 1.
        XCTAssertEqual(change(&tabs, current: code, old: 2, new: 1), [1])
        XCTAssertEqual(tabs.select(.projects, current: code, visible: all), [500, 2])
    }

    func testANewSessionFromAProjectScreenKeepsTheScreenUnderIt() {
        var tabs = model(on: .projects)
        XCTAssertEqual(change(&tabs, current: [500], old: 1, new: 2, started: true), [500, 2])
        XCTAssertEqual(tabs.selected, .projects)
    }

    func testANewSessionReplacesTheOneShown() {
        var tabs = model(on: .code)
        XCTAssertEqual(change(&tabs, current: [1], old: 1, new: 2, started: true), [2])
    }

    func testARemovedSessionLeavesEveryTabAndKeepsTheScreensUnderIt() {
        var tabs = model(on: .code)
        _ = tabs.select(.projects, current: [1], visible: all)
        XCTAssertEqual(change(&tabs, current: [500, 1], old: 1, new: nil), [500])
        XCTAssertEqual(tabs.select(.code, current: [500], visible: all), [])
    }

    func testARemovedSessionThatIsNotShownChangesNothingOnScreen() {
        var tabs = model(on: .projects)
        XCTAssertEqual(change(&tabs, current: [500], old: 1, new: nil), [500])
    }

    func testAResolvedPlaceholderIsReplacedInATabTheyLeft() {
        var tabs = model(on: .code)
        _ = tabs.select(.projects, current: [1], visible: all)
        tabs.replaceSaved(1, with: 2)
        XCTAssertEqual(tabs.select(.code, current: [], visible: all), [2])
    }

    func testARestoredWorkspaceSessionMovesToProductivityOnceTheListLoads() {
        var tabs = model(on: .code)
        tabs.refile(current: [901], isProductivity: { $0 >= 900 }, visible: all)
        XCTAssertEqual(tabs.selected, .productivity, "the screen stays and its tab is selected")
        XCTAssertEqual(tabs.select(.code, current: [901], visible: all), [])
    }

    func testRefilingDoesNotMoveSomeoneInAnotherTab() {
        var tabs = model(on: .code)
        _ = tabs.select(.projects, current: [901], visible: all)
        tabs.refile(current: [500], isProductivity: { $0 >= 900 }, visible: all)
        XCTAssertEqual(tabs.selected, .projects)
        XCTAssertEqual(tabs.select(.code, current: [500], visible: all), [], "Code forgets the workspace session")
    }

    func testRefilingLeavesACodeSessionInCode() {
        var tabs = model(on: .code)
        tabs.refile(current: [1], isProductivity: { $0 >= 900 }, visible: all)
        XCTAssertEqual(tabs.selected, .code)
    }

    func testAHiddenSelectedTabBehavesAsCode() {
        var tabs = model(on: .productivity)
        let two = AreaTabs.visible(hasProductivity: false)
        XCTAssertEqual(tabs.sessionChanged(current: [], old: nil, new: 1, owner: .code, startedByPerson: false,
                                           visible: two, keeping: { _ in false }), [1])
        XCTAssertEqual(tabs.select(.projects, current: [1], visible: two), [])
        XCTAssertEqual(tabs.select(.code, current: [], visible: two), [1])
    }

    func testTheTabIsStoredOnTheDevice() throws {
        let suite = "AreaTabsTests.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        XCTAssertEqual(AreaTabs.stored(in: defaults), .code)
        AreaTabs.store(.projects, in: defaults)
        XCTAssertEqual(AreaTabs.stored(in: defaults), .projects)
    }
}

/// The Productivity state and this device's hidden choice (28.3, contract section 6).
final class AreaTabsProductivityStateTests: XCTestCase {
    func testOnShowsAllThreeTabsWhetherOrNotHidden() {
        XCTAssertEqual(AreaTabs.visible(productivity: .on, hidden: false), [.code, .projects, .productivity])
        XCTAssertEqual(AreaTabs.visible(productivity: .on, hidden: true), [.code, .projects, .productivity],
                       "a turned-on gateway brings the tab back by itself")
    }

    func testOffShowsTheTabUnlessThisDeviceHidIt() {
        XCTAssertEqual(AreaTabs.visible(productivity: .off, hidden: false), [.code, .projects, .productivity])
        XCTAssertEqual(AreaTabs.visible(productivity: .off, hidden: true), [.code, .projects])
    }

    func testUnknownShowsNoWorkspaceTabAsBefore() {
        XCTAssertEqual(AreaTabs.visible(productivity: .unknown, hidden: false), [.code, .projects])
        XCTAssertEqual(AreaTabs.visible(productivity: .unknown, hidden: true), [.code, .projects])
    }

    func testTheOldRuleIsUnchanged() {
        XCTAssertEqual(AreaTabs.visible(hasProductivity: true), [.code, .projects, .productivity])
        XCTAssertEqual(AreaTabs.visible(hasProductivity: false), [.code, .projects])
    }

    func testTheHiddenChoiceIsKeptPerServerAndCanBeCleared() throws {
        let suite = "areatabs-hidden-\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let one = UUID()
        let two = UUID()

        XCTAssertFalse(AreaTabs.isProductivityHidden(serverId: one, in: defaults))
        AreaTabs.setProductivityHidden(true, serverId: one, in: defaults)
        XCTAssertTrue(AreaTabs.isProductivityHidden(serverId: one, in: defaults))
        XCTAssertFalse(AreaTabs.isProductivityHidden(serverId: two, in: defaults), "another server is not hidden")

        AreaTabs.setProductivityHidden(true, serverId: one, in: defaults)
        AreaTabs.setProductivityHidden(false, serverId: one, in: defaults)
        XCTAssertFalse(AreaTabs.isProductivityHidden(serverId: one, in: defaults))

        AreaTabs.setProductivityHidden(true, serverId: two, in: defaults)
        AreaTabs.forgetProductivityHidden(serverId: two, in: defaults)
        XCTAssertFalse(AreaTabs.isProductivityHidden(serverId: two, in: defaults), "a removed server forgets its choice")
    }
}
