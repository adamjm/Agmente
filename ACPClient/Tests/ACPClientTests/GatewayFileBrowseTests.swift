import XCTest
import ACP
@testable import ACPClient

private final class FileBrowseFakeGateway: GatewayCalling, @unchecked Sendable {
    var calls: [(method: String, params: ACP.Value?)] = []
    var result: ACP.Value = .null
    var error: Error?

    func gatewayCall(method: String, params: ACP.Value?) async throws -> ACP.Value {
        calls.append((method, params))
        if let error { throw error }
        return result
    }
}

private func changedRefusal() -> ACPServiceError {
    ACPServiceError.rpcData(
        id: .number(1),
        error: ACPError.serverError(code: -32001, message: "The file changed."),
        data: .object(["reason": .string("changed")])
    )
}

final class GatewayFileBrowseTests: XCTestCase {
    func testListDecodesFoldersAndIgnoresUnknownFields() async throws {
        let fake = FileBrowseFakeGateway()
        fake.result = .object([
            "path": .string(""),
            "futureField": .bool(true),
            "entries": .array([
                .object(["name": .string("src"), "kind": .string("dir"), "size": .null, "modified": .string("2026-12-25T10:00:00Z")]),
                .object(["name": .string(".env"), "kind": .string("file"), "hidden": .bool(true), "modified": .null, "extra": .int(1)]),
            ]),
            "nextCursor": .string("abc"),
        ])
        let page = try await GatewayClient(fake).listFiles(projectId: "p1")

        XCTAssertEqual(page.entries.map(\.name), ["src", ".env"])
        XCTAssertEqual(page.entries[0].kind, .dir)
        XCTAssertFalse(page.entries[0].isHidden)
        XCTAssertNotNil(page.entries[0].modifiedDate)
        XCTAssertTrue(page.entries[1].isHidden)
        XCTAssertNil(page.entries[1].size)
        XCTAssertEqual(page.nextCursor, "abc")
        XCTAssertEqual(fake.calls.first?.method, "_acpcode/files/list")
        XCTAssertEqual(fake.calls.first?.params?["path"]?.stringValue, "")
        XCTAssertNil(fake.calls.first?.params?["cursor"])
    }

    func testListSendsTheCursorAndPath() async throws {
        let fake = FileBrowseFakeGateway()
        fake.result = .object(["path": .string("docs"), "entries": .array([])])
        _ = try await GatewayClient(fake).listFiles(projectId: "p1", path: "docs", cursor: "next")
        XCTAssertEqual(fake.calls.first?.params?["path"]?.stringValue, "docs")
        XCTAssertEqual(fake.calls.first?.params?["cursor"]?.stringValue, "next")
    }

    func testUnknownEntryKindIsAnErrorNotACrash() async {
        let fake = FileBrowseFakeGateway()
        fake.result = .object([
            "path": .string(""),
            "entries": .array([.object(["name": .string("x"), "kind": .string("symlink")])]),
        ])
        do {
            _ = try await GatewayClient(fake).listFiles(projectId: "p1")
            XCTFail("an unknown kind must be refused")
        } catch let error as GatewayError {
            XCTAssertEqual(error, .invalidResponse("files/list"))
        } catch {
            XCTFail("unexpected error \(error)")
        }
    }

    func testMissingEntriesIsAnError() async {
        let fake = FileBrowseFakeGateway()
        fake.result = .object(["path": .string("")])
        do {
            _ = try await GatewayClient(fake).listFiles(projectId: "p1")
            XCTFail("missing entries must be refused")
        } catch {
            XCTAssertEqual(error as? GatewayError, .invalidResponse("files/list"))
        }
    }

    func testReadDecodesTheChunkBytes() async throws {
        let fake = FileBrowseFakeGateway()
        let bytes = Data("hello, file".utf8)
        fake.result = .object([
            "contentBase64": .string(bytes.base64EncodedString()),
            "offset": .int(0),
            "size": .int(bytes.count),
            "etag": .string("e1"),
            "eof": .bool(true),
            "mime": .string("text/plain"),
            "modified": .string("2026-12-25T10:00:00Z"),
        ])
        let chunk = try await GatewayClient(fake).readFile(projectId: "p1", path: "a.txt")

        XCTAssertEqual(chunk.data, bytes)
        XCTAssertEqual(chunk.size, bytes.count)
        XCTAssertEqual(chunk.etag, "e1")
        XCTAssertTrue(chunk.eof)
        XCTAssertEqual(chunk.mime, "text/plain")
        XCTAssertEqual(fake.calls.first?.params?["length"]?.intValue, GatewayFileRules.chunkBytes)
        XCTAssertEqual(fake.calls.first?.params?["offset"]?.intValue, 0)
    }

    func testReadRejectsBadBase64() async {
        let fake = FileBrowseFakeGateway()
        fake.result = .object([
            "contentBase64": .string("%%% not base64"),
            "offset": .int(0), "size": .int(3), "etag": .string("e"), "eof": .bool(true),
        ])
        do {
            _ = try await GatewayClient(fake).readFile(projectId: "p1", path: "a.txt")
            XCTFail("bad base64 must be refused")
        } catch {
            XCTAssertEqual(error as? GatewayError, .invalidResponse("files/read"))
        }
    }

    func testReadSendsTheEtagAndReportsAChangedFile() async {
        let fake = FileBrowseFakeGateway()
        fake.error = changedRefusal()
        do {
            _ = try await GatewayClient(fake).readFile(projectId: "p1", path: "a.txt", offset: 262_144, etag: "old")
            XCTFail("a changed file must throw")
        } catch {
            XCTAssertEqual(error as? GatewayFileError, .changed)
        }
        XCTAssertEqual(fake.calls.first?.params?["etag"]?.stringValue, "old")
        XCTAssertEqual(fake.calls.first?.params?["offset"]?.intValue, 262_144)
    }

    func testOtherReadRefusalsKeepTheirText() async {
        let fake = FileBrowseFakeGateway()
        fake.error = ACPServiceError.rpcData(
            id: .number(1),
            error: ACPError.serverError(code: -32602, message: "Not a file."),
            data: .object(["reason": .string("too_large")])
        )
        do {
            _ = try await GatewayClient(fake).readFile(projectId: "p1", path: "big.bin")
            XCTFail("a refusal must throw")
        } catch {
            XCTAssertEqual(error as? GatewayError, .rpc(code: -32602, message: "Not a file."))
        }
    }

    func testArtifactsListByRunOrSession() async throws {
        let fake = FileBrowseFakeGateway()
        fake.result = .object([
            "projectId": .string("p1"),
            "artifacts": .array([
                .object(["path": .string("report.md"), "size": .int(12), "modified": .string("2026-12-25T10:00:00Z"), "turn": .int(2)]),
            ]),
            "truncated": .bool(false),
        ])
        let list = try await GatewayClient(fake).listArtifacts(runId: "run-1")
        XCTAssertEqual(list.projectId, "p1")
        XCTAssertEqual(list.artifacts.first?.path, "report.md")
        XCTAssertEqual(list.artifacts.first?.turn, 2)
        XCTAssertEqual(fake.calls.first?.method, "_acpcode/artifacts/list")
        XCTAssertEqual(fake.calls.first?.params?["runId"]?.stringValue, "run-1")
        XCTAssertNil(fake.calls.first?.params?["sessionId"])
    }

    func testArtifactsWithAnUnknownShapeIsAnError() async {
        let fake = FileBrowseFakeGateway()
        fake.result = .object(["artifacts": .string("nope")])
        do {
            _ = try await GatewayClient(fake).listArtifacts(sessionId: "s1")
            XCTFail("a bad shape must be refused")
        } catch {
            XCTAssertEqual(error as? GatewayError, .invalidResponse("artifacts/list"))
        }
    }
}
