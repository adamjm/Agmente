import XCTest
@testable import ACPCode

// A file name in a tool row's title opens a file only when it is a file inside the project (FR-86). Nothing outside
// the project, no URL, no `..`, and no name without an extension. The gateway still decides about secrets.

final class ToolRowPathTests: XCTestCase {
    private let root = "/Users/owner/Projects/app"

    func testARelativeFileNameInTheTitleIsFound() {
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read src/main.swift", projectPath: root), ["src/main.swift"])
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Write notes.md", projectPath: root), ["notes.md"])
    }

    func testAnAbsolutePathInsideTheProjectBecomesRelative() {
        XCTAssertEqual(
            ToolRowFilePaths.projectPaths(in: "Edit \(root)/docs/plan.md", projectPath: root),
            ["docs/plan.md"]
        )
        XCTAssertEqual(
            ToolRowFilePaths.projectPaths(in: "Edit \(root)/a.txt", projectPath: root + "/"),
            ["a.txt"],
            "a trailing slash on the project folder does not matter"
        )
    }

    func testAnAbsolutePathOutsideTheProjectIsNotALink() {
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read /etc/passwd.txt", projectPath: root), [])
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read /Users/owner/Projects/app2/x.md", projectPath: root), [],
                       "a sibling folder with the same start is not inside the project")
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read \(root)", projectPath: root), [])
    }

    func testParentParts_homePathsAndUrlsAreNotLinks() {
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read ../secret.txt", projectPath: root), [])
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read a/../../b.txt", projectPath: root), [])
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read ~/notes.txt", projectPath: root), [])
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Open https://example.com/page.html", projectPath: root), [])
    }

    func testAPlainWordOrNameWithoutAnExtensionIsNotALink() {
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Run the tests", projectPath: root), [])
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Run Makefile", projectPath: root), [])
    }

    func testALineNumberAndTrailingPunctuationAreRemoved() {
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read main.swift:42", projectPath: root), ["main.swift"])
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read \"lib/util.ts\".", projectPath: root), ["lib/util.ts"])
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read (config.json)", projectPath: root), ["config.json"])
    }

    func testControlCharactersAndBackslashesAreRefused() {
        XCTAssertNil(ToolRowFilePaths.relativePath(from: "a\\b.txt", root: root))
        XCTAssertFalse(ToolRowFilePaths.isSafeRelative("a\u{1}b.txt"))
        XCTAssertFalse(ToolRowFilePaths.isSafeRelative("a//b.txt"))
    }

    func testRepeatsAreOnceAndTheRowShowsAtMostThree() {
        let title = "Read a.md and a.md then b.md c.md d.md"
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: title, projectPath: root), ["a.md", "b.md", "c.md"])
    }

    func testAProjectFolderThatIsNotAbsoluteMatchesNoAbsolutePath() {
        XCTAssertNil(ToolRowFilePaths.normalizedRoot("relative/folder"))
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read /x/y.md", projectPath: "relative"), [])
        XCTAssertEqual(ToolRowFilePaths.projectPaths(in: "Read y.md", projectPath: "relative"), ["y.md"])
    }
}
