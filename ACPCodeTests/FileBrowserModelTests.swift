import XCTest
import ACPClient
@testable import ACPCode

// The Files screen's model (FR-86): one level at a time, folders first, hidden entries never opened, pages, and
// a refusal shown as text. The source is a fake; nothing touches the network.

/// A gateway file source that answers from fixed pages and records each call.
final class FakeProjectFileSource: ProjectFileSource, @unchecked Sendable {
    private let lock = NSLock()
    private var listPages: [String: [GatewayFileListPage]] = [:]
    private var listError: Error?
    private(set) var listCalls: [(path: String, cursor: String?)] = []

    func setPages(_ pages: [GatewayFileListPage], for path: String = "") {
        lock.lock(); defer { lock.unlock() }
        listPages[path] = pages
    }

    func failListing(_ error: Error) {
        lock.lock(); defer { lock.unlock() }
        listError = error
    }

    func listFiles(projectId: String, path: String, cursor: String?) async throws -> GatewayFileListPage {
        lock.lock()
        listCalls.append((path, cursor))
        let error = listError
        var pages = listPages[path] ?? []
        let page: GatewayFileListPage? = pages.isEmpty ? nil : pages.removeFirst()
        listPages[path] = pages
        lock.unlock()
        if let error { throw error }
        guard let page else { return GatewayFileListPage(path: path, entries: []) }
        return page
    }

    var readChunks: [GatewayFileChunk] = []
    var readCalls: [(offset: Int, length: Int, etag: String?)] = []
    var readError: Error?

    func readFile(projectId: String, path: String, offset: Int, length: Int, etag: String?) async throws -> GatewayFileChunk {
        lock.lock()
        readCalls.append((offset, length, etag))
        let error = readError
        let chunk: GatewayFileChunk? = readChunks.isEmpty ? nil : readChunks.removeFirst()
        lock.unlock()
        if let error { throw error }
        guard let chunk else { throw GatewayError.invalidResponse("files/read") }
        return chunk
    }

    var artifactList = GatewayArtifactList(projectId: "p1", artifacts: [])
    var artifactError: Error?
    private(set) var artifactScopes: [(sessionId: String?, runId: String?)] = []

    func listArtifacts(sessionId: String?, runId: String?) async throws -> GatewayArtifactList {
        lock.lock()
        artifactScopes.append((sessionId, runId))
        let error = artifactError
        let list = artifactList
        lock.unlock()
        if let error { throw error }
        return list
    }
}

@MainActor
final class FileBrowserModelTests: XCTestCase {
    private func entry(_ name: String, _ kind: GatewayFileKind, hidden: Bool = false) -> GatewayFileEntry {
        GatewayFileEntry(name: name, kind: kind, size: hidden ? nil : 12, modified: nil, hidden: hidden ? true : nil)
    }

    func testFoldersComeFirstThenNamesInReadingOrder() {
        let sorted = FileBrowserModel.sorted([
            entry("zeta.txt", .file),
            entry("beta", .dir),
            entry("Alpha.md", .file),
            entry("alpha", .dir),
        ])
        XCTAssertEqual(sorted.map(\.name), ["alpha", "beta", "Alpha.md", "zeta.txt"])
    }

    func testAHiddenEntryIsListedButNeverOpened() {
        XCTAssertFalse(FileBrowserModel.canOpen(entry(".env", .file, hidden: true)))
        XCTAssertFalse(FileBrowserModel.canOpen(entry("keys", .dir)))
        XCTAssertTrue(FileBrowserModel.canOpen(entry("report.md", .file)))
    }

    func testChildPathsStayInsideTheProject() {
        XCTAssertEqual(FileBrowserModel.childPath(parent: "", name: "src"), "src")
        XCTAssertEqual(FileBrowserModel.childPath(parent: "src/app", name: "main.swift"), "src/app/main.swift")
    }

    func testLoadShowsTheFirstPageSortedAndAnotherPageCanBeLoaded() async {
        let source = FakeProjectFileSource()
        source.setPages([
            GatewayFileListPage(path: "", entries: [entry("b.txt", .file)], nextCursor: "c2"),
            GatewayFileListPage(path: "", entries: [entry("a", .dir)], nextCursor: nil),
        ])
        let model = FileBrowserModel(projectId: "p1", source: source)

        await model.load()
        XCTAssertEqual(model.entries.map(\.name), ["b.txt"])
        XCTAssertTrue(model.hasMore)

        await model.loadMore()
        XCTAssertEqual(model.entries.map(\.name), ["a", "b.txt"], "folders still come first across pages")
        XCTAssertFalse(model.hasMore)
        XCTAssertEqual(source.listCalls.last?.cursor, "c2")
    }

    func testARefusalIsShownAsTextAndTheListIsCleared() async {
        let source = FakeProjectFileSource()
        source.failListing(GatewayError.rpc(code: -32602, message: "That folder is outside the project."))
        let model = FileBrowserModel(projectId: "p1", path: "x", source: source)

        await model.load()
        XCTAssertEqual(model.errorText, "That folder is outside the project.")
        XCTAssertTrue(model.entries.isEmpty)
    }

    func testABrokenReplyGivesAPlainSentence() async {
        let source = FakeProjectFileSource()
        source.failListing(GatewayError.invalidResponse("files/list"))
        let model = FileBrowserModel(projectId: "p1", source: source)

        await model.load()
        XCTAssertEqual(model.errorText, "The gateway could not read this. Try again.")
    }

    func testTheBreadcrumbAndFolderNameFollowThePath() {
        let model = FileBrowserModel(projectId: "p1", path: "docs/notes", source: FakeProjectFileSource())
        XCTAssertEqual(model.breadcrumb, ["docs", "notes"])
        XCTAssertEqual(model.folderName, "notes")
        XCTAssertEqual(model.childPath(for: entry("day1.md", .file)), "docs/notes/day1.md")
    }
}
