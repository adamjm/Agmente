import XCTest
import ACPClient
@testable import ACPCode

// The chunked download (FR-86, D-166): chunks with an etag, one restart when the file changes, a plain refusal
// when it changes twice, the 100 MiB cap, cancel, a protected staging folder that is emptied, and file content
// that never reaches the server log.

/// One scripted answer of a fake gateway read.
private enum ReadStep {
    case chunk(offset: Int, bytes: Data, size: Int, etag: String, eof: Bool)
    case changed
    case refused(Error)
}

/// A file source that answers reads from a script, in order, and records what each read asked for.
private final class ScriptedFileSource: ProjectFileSource, @unchecked Sendable {
    private let lock = NSLock()
    private var steps: [ReadStep]
    private(set) var asked: [(offset: Int, etag: String?)] = []

    init(_ steps: [ReadStep]) {
        self.steps = steps
    }

    func listFiles(projectId: String, path: String, cursor: String?) async throws -> GatewayFileListPage {
        GatewayFileListPage(path: path, entries: [])
    }

    func readFile(projectId: String, path: String, offset: Int, length: Int, etag: String?) async throws -> GatewayFileChunk {
        lock.lock()
        asked.append((offset, etag))
        let step = steps.isEmpty ? nil : steps.removeFirst()
        lock.unlock()
        switch step {
        case .chunk(let at, let bytes, let size, let etag, let eof)?:
            return GatewayFileChunk(data: bytes, offset: at, size: size, etag: etag, eof: eof, mime: nil, modified: nil)
        case .changed?:
            throw GatewayFileError.changed
        case .refused(let error)?:
            throw error
        case nil:
            throw GatewayError.invalidResponse("files/read")
        }
    }

    func listArtifacts(sessionId: String?, runId: String?) async throws -> GatewayArtifactList {
        GatewayArtifactList(projectId: "p1", artifacts: [])
    }
}

final class FileDownloaderTests: XCTestCase {
    private var root: URL!

    override func setUp() {
        super.setUp()
        root = FileManager.default.temporaryDirectory.appendingPathComponent("downloader-tests-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDown() {
        try? FileManager.default.removeItem(at: root)
        super.tearDown()
    }

    private var stagedItems: [String] {
        (try? FileManager.default.contentsOfDirectory(atPath: root.path)) ?? []
    }

    func testChunksAreJoinedInOrderAndTheEtagIsAskedForAfterTheFirst() async throws {
        let source = ScriptedFileSource([
            .chunk(offset: 0, bytes: Data("abcd".utf8), size: 6, etag: "e1", eof: false),
            .chunk(offset: 4, bytes: Data("ef".utf8), size: 6, etag: "e1", eof: true),
        ])
        let result = try await FileDownloader(stagingRoot: root)
            .download(projectId: "p1", path: "docs/Plan.md", source: source)

        XCTAssertEqual(try Data(contentsOf: result.url), Data("abcdef".utf8))
        XCTAssertEqual(result.size, 6)
        XCTAssertEqual(source.asked.map(\.offset), [0, 4])
        XCTAssertNil(source.asked[0].etag)
        XCTAssertEqual(source.asked[1].etag, "e1")
    }

    func testAFileThatChangesOnceIsReadAgainFromTheStart() async throws {
        let source = ScriptedFileSource([
            .chunk(offset: 0, bytes: Data("old-".utf8), size: 6, etag: "e1", eof: false),
            .changed,
            .chunk(offset: 0, bytes: Data("new-".utf8), size: 6, etag: "e2", eof: false),
            .chunk(offset: 4, bytes: Data("ok".utf8), size: 6, etag: "e2", eof: true),
        ])
        let result = try await FileDownloader(stagingRoot: root)
            .download(projectId: "p1", path: "a.txt", source: source)

        XCTAssertEqual(try Data(contentsOf: result.url), Data("new-ok".utf8), "no bytes of the old version remain")
        XCTAssertEqual(source.asked.map(\.offset), [0, 4, 0, 4])
        XCTAssertEqual(source.asked.map(\.etag), [nil, "e1", nil, "e2"], "the second pass asks for the new etag")
    }

    func testAnAnswerThatEndsEarlyIsNotTheFile() async {
        let source = ScriptedFileSource([.chunk(offset: 0, bytes: Data("abcd".utf8), size: 9, etag: "e1", eof: true)])
        do {
            _ = try await FileDownloader(stagingRoot: root).download(projectId: "p1", path: "a.txt", source: source)
            XCTFail("a cut file must not be shown as the whole one")
        } catch {}
        XCTAssertTrue(stagedItems.isEmpty)
    }

    func testClosingOnePreviewLeavesAnothersFile() async throws {
        let downloader = FileDownloader(stagingRoot: root)
        let step = ReadStep.chunk(offset: 0, bytes: Data("ab".utf8), size: 2, etag: "e", eof: true)
        let first = try await downloader.download(projectId: "p1", path: "a.txt", source: ScriptedFileSource([step]))
        let second = try await downloader.download(projectId: "p1", path: "b.txt", source: ScriptedFileSource([step]))
        FileDownloader.discard(first.url)
        XCTAssertFalse(FileManager.default.fileExists(atPath: first.url.deletingLastPathComponent().path))
        XCTAssertTrue(FileManager.default.fileExists(atPath: second.url.path))
    }

    func testAFileThatChangesTwiceFailsAndLeavesNothingStaged() async {
        let source = ScriptedFileSource([
            .chunk(offset: 0, bytes: Data("abcd".utf8), size: 6, etag: "e1", eof: false),
            .changed,
            .chunk(offset: 0, bytes: Data("wxyz".utf8), size: 6, etag: "e2", eof: false),
            .changed,
        ])
        do {
            _ = try await FileDownloader(stagingRoot: root).download(projectId: "p1", path: "a.txt", source: source)
            XCTFail("a second change must fail")
        } catch {
            XCTAssertEqual(error as? FileDownloadError, .changedTwice)
        }
        XCTAssertTrue(stagedItems.isEmpty)
    }

    func testAFileOverTheCapIsRefusedBeforeAnyByteIsKept() async {
        let size = GatewayFileRules.maxDownloadBytes + 1
        let source = ScriptedFileSource([.chunk(offset: 0, bytes: Data(), size: size, etag: "e", eof: true)])
        do {
            _ = try await FileDownloader(stagingRoot: root).download(projectId: "p1", path: "big.bin", source: source)
            XCTFail("a file over 100 MiB must be refused")
        } catch {
            XCTAssertEqual(error as? FileDownloadError, .tooLarge)
        }
        XCTAssertTrue(stagedItems.isEmpty)
    }

    func testAGatewayRefusalIsPassedOnAndStagesNothing() async {
        let source = ScriptedFileSource([.refused(GatewayError.rpc(code: -32602, message: "Not a file."))])
        do {
            _ = try await FileDownloader(stagingRoot: root).download(projectId: "p1", path: "x.txt", source: source)
            XCTFail("a refusal must throw")
        } catch {
            XCTAssertEqual(error as? GatewayError, .rpc(code: -32602, message: "Not a file."))
        }
        XCTAssertTrue(stagedItems.isEmpty)
    }

    func testACancelledDownloadStagesNothing() async {
        let source = ScriptedFileSource([.chunk(offset: 0, bytes: Data("a".utf8), size: 1, etag: "e", eof: true)])
        let downloader = FileDownloader(stagingRoot: root)
        let task = Task { try await downloader.download(projectId: "p1", path: "a.txt", source: source) }
        task.cancel()
        do {
            _ = try await task.value
            XCTFail("a cancelled download must not finish")
        } catch {
            XCTAssertTrue(error is CancellationError)
        }
        XCTAssertTrue(stagedItems.isEmpty)
    }

    func testTheLocalNameIsTheLastPartOfThePath() async throws {
        let source = ScriptedFileSource([.chunk(offset: 0, bytes: Data("x".utf8), size: 1, etag: "e", eof: true)])
        let result = try await FileDownloader(stagingRoot: root)
            .download(projectId: "p1", path: "reports/Q4 summary.pdf", source: source)
        XCTAssertEqual(result.url.lastPathComponent, "Q4 summary.pdf")
        XCTAssertTrue(result.url.path.hasPrefix(root.path), "the file stays in the staging folder")
    }

    func testEmptyingTheStagingFolderRemovesEverything() throws {
        let folder = root.appendingPathComponent("one", isDirectory: true)
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        try Data("x".utf8).write(to: folder.appendingPathComponent("a.txt"))
        FileDownloader.emptyStaging(at: root)
        XCTAssertTrue(stagedItems.isEmpty)
    }
}

final class FileNamingTests: XCTestCase {
    /// QuickLook opens by the local name, so a page may not reach it under either name (FR-39).
    func testAPageNeverReachesQuickLook() {
        for name in ["page.html ", "a.HTML", "a.xhtml", "a.xht", "a.shtml", "x.svg", String(repeating: "a", count: 115) + ".html-notes",
                     "a.webarchive", "a.mht", "a.mhtml "] {
            let local = FileNaming.localName(for: "docs/" + name)
            XCTAssertNotEqual(FilePreviewKind.kind(projectName: name, localName: local), .other, name)
        }
        XCTAssertEqual(FilePreviewKind.kind(projectName: "report.pdf", localName: "report.pdf"), .other)
    }

    func testTheLocalNameIsSafeForAFileSystem() {
        XCTAssertEqual(FileNaming.localName(for: "../../etc/passwd"), "passwd")
        XCTAssertEqual(FileNaming.localName(for: "a/b:c?.txt"), "b_c_.txt")
        XCTAssertEqual(FileNaming.localName(for: "/.hidden"), "hidden")
        XCTAssertEqual(FileNaming.localName(for: "Résumé.pdf"), "R_sum_.pdf")
        XCTAssertEqual(FileNaming.localName(for: ""), "file")
        XCTAssertEqual(FileNaming.localName(for: "x/...."), "file")
    }

    func testTheLocalNameIsCappedInBytes() {
        let name = FileNaming.localName(for: String(repeating: "a", count: 300) + ".txt")
        XCTAssertLessThanOrEqual(name.utf8.count, FileNaming.maxBytes)
    }

    func testThePreviewKindComesFromTheName() {
        XCTAssertEqual(FilePreviewKind.kind(forName: "index.html"), .html)
        XCTAssertEqual(FilePreviewKind.kind(forName: "chart.SVG"), .html)
        XCTAssertEqual(FilePreviewKind.kind(forName: "notes.md"), .text)
        XCTAssertEqual(FilePreviewKind.kind(forName: "CONFIG.JSON"), .text)
        XCTAssertEqual(FilePreviewKind.kind(forName: "photo.png"), .other)
        XCTAssertEqual(FilePreviewKind.kind(forName: "report.pdf"), .other)
    }
}

/// File content never reaches the server log (FR-86): `logWire` prints a `contentBase64` value as a short stub,
/// however short the file is.
final class FileContentLogTests: XCTestCase {
    private let secretText = "the quarterly figures are confidential"

    func testAShortContentBase64IsNotPrintedInTheJSONRPCLog() {
        let encoded = Data(secretText.utf8).base64EncodedString()
        let json = #"{"id":1,"result":{"contentBase64":"\#(encoded)","offset":0,"size":38}}"#
        let line = JSONRPCFormatter.compact(data: Data(json.utf8))
        XCTAssertFalse(line.contains(encoded))
        XCTAssertTrue(line.contains("file content not logged"))
    }

    func testAShortContentBase64IsNotPrintedInTheACPLog() {
        let encoded = Data(secretText.utf8).base64EncodedString()
        let json = #"{"result":{"contentBase64":"\#(encoded)"}}"#
        let line = ACPMessageFormatter.compact(data: Data(json.utf8))
        XCTAssertFalse(line.contains(encoded))
    }
}
