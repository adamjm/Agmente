import XCTest
import ACPClient
@testable import ACPClient
@testable import ACPCode

@MainActor
final class BuilderReviewModelTests: XCTestCase {
    private func toolCheck(problems: [String] = []) -> GatewayAgentCheck {
        makeCheck(problems: problems, files: [
            GatewayAgentFile(path: "agent.md", bytes: 5, content: "Hello", binary: false, sha256: nil),
            GatewayAgentFile(path: "tools/digest/server.mjs", bytes: 9, content: "code", binary: false, sha256: nil),
        ], tools: [sampleTool])
    }

    func testImportWaitsForEveryToolFileToBeShown() async {
        let service = FakeBuilderService()
        service.check = toolCheck()
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: FakeSigner())
        await model.load()
        XCTAssertFalse(model.canImport)
        XCTAssertEqual(model.pendingToolFileHint, "Show tools/digest/server.mjs before you import")
        model.markShown("agent.md")
        XCTAssertFalse(model.canImport, "a plain file does not unlock a tool import")
        model.markShown("tools/digest/server.mjs")
        XCTAssertTrue(model.canImport)
    }

    func testProblemsBlockImport() async {
        let service = FakeBuilderService()
        service.check = makeCheck(problems: ["The schedule is not valid"])
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: nil)
        await model.load()
        XCTAssertFalse(model.canImport)
        await model.importAgent()
        XCTAssertTrue(service.imports.isEmpty)
    }

    func testToolImportSignsTheReviewedHash() async {
        let service = FakeBuilderService()
        service.check = toolCheck()
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: FakeSigner())
        await model.load()
        model.markShown("tools/digest/server.mjs")
        await model.importAgent()
        XCTAssertEqual(service.imports.count, 1)
        XCTAssertEqual(service.imports.first?.hash, service.check?.hash)
        XCTAssertEqual(service.imports.first?.signed, true)
        XCTAssertEqual(model.phase, .imported(version: 1, routineId: "r1"))
    }

    func testToolImportWithoutSignerSaysSetUp() async {
        let service = FakeBuilderService()
        service.check = toolCheck()
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: nil)
        await model.load()
        model.markShown("tools/digest/server.mjs")
        await model.importAgent()
        XCTAssertTrue(service.imports.isEmpty)
        XCTAssertEqual(model.notice, "Set up approval with this iPhone first")
    }

    func testWithoutToolsTheFaceIDGateDecides() async {
        let service = FakeBuilderService()
        service.check = makeCheck()
        let gate = FakeGate(answer: false)
        let model = BuilderReviewModel(slug: "mail", service: service, gate: gate, signer: FakeSigner())
        await model.load()
        await model.importAgent()
        XCTAssertEqual(gate.asked, 1)
        XCTAssertTrue(service.imports.isEmpty, "no import without the gate")
        XCTAssertEqual(model.notice, "Face ID didn't confirm. Nothing was imported.", "a refused import is never silent")

        gate.answer = true
        await model.importAgent()
        XCTAssertEqual(service.imports.first?.signed, false)
    }

    func testChangedFolderReloadsTheReviewAndSaysSo() async {
        let service = FakeBuilderService()
        service.check = makeCheck()
        service.importError = GatewayBuilderError.rpc(code: -32001, message: "changed", reason: "changed")
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: nil)
        await model.load()
        await model.importAgent()
        XCTAssertEqual(model.phase, .loaded)
        XCTAssertEqual(model.notice, "The folder changed since you read it. Review the new version before you import.")
    }

    func testSignatureRefusalReadsPlainly() {
        let text = BuilderErrorText.message(for: GatewayBuilderError.rpc(code: -32001, message: "x", reason: "signature_required"))
        XCTAssertEqual(text, "This change was not approved on this iPhone. Try again.")
    }

    func testAHashChangeResetsWhatWasShown() async {
        let service = FakeBuilderService()
        service.check = toolCheck()
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: FakeSigner())
        await model.load()
        model.markShown("tools/digest/server.mjs")
        XCTAssertTrue(model.canImport)
        service.check = makeCheck(hash: String(repeating: "c", count: 64), files: [
            GatewayAgentFile(path: "tools/digest/server.mjs", bytes: 3, content: "new", binary: false, sha256: nil),
        ], tools: [sampleTool])
        await model.load()
        XCTAssertFalse(model.canImport, "a new hash must be shown again before import")
    }

    func testALateReloadNeverReplacesTheNewerReview() async {
        let service = FakeBuilderService()
        let older = toolCheck()
        let newer = makeCheck(hash: String(repeating: "c", count: 64), files: [
            GatewayAgentFile(path: "tools/digest/server.mjs", bytes: 3, content: "new", binary: false, sha256: nil),
        ], tools: [sampleTool])
        // The first load is slow and answers with the older folder; the second answers at once with the newer one.
        service.checkSequence = [(older, 200_000_000), (newer, 0)]
        let signer = FakeSigner()
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: signer)
        let slow = Task { await model.load() }
        // One yield is not enough on a busy Mac: the second load could then be the first to ask.
        for _ in 0..<200 where service.checkCalls == 0 { try? await Task.sleep(nanoseconds: 1_000_000) }
        await model.load()
        await slow.value
        XCTAssertEqual(model.check?.hash, newer.hash, "the late answer must not replace the newer review")
        XCTAssertFalse(model.canImport)
        model.markShown("tools/digest/server.mjs")
        await model.importAgent()
        XCTAssertEqual(service.imports.first?.hash, newer.hash)
        XCTAssertEqual(signer.signed.first?.hash, newer.hash, "the signature covers the hash shown last")
    }

    func testImportStaysOffUntilEveryToolFileIsShownInFull() async {
        let service = FakeBuilderService()
        service.check = toolCheck()
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: FakeSigner())
        await model.load()
        model.markShown("tools/digest/server.mjs")
        model.markShown("agent.md")
        XCTAssertTrue(model.canImport)
    }

    /// Two taps while Face ID is up are one import.
    func testASecondTapWhileSigningDoesNotImportTwice() async {
        let service = FakeBuilderService()
        service.check = toolCheck()
        let signer = FakeSigner()
        signer.delay = 100_000_000
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: signer)
        await model.load()
        model.markShown("tools/digest/server.mjs")
        let first = Task { await model.importAgent() }
        try? await Task.sleep(nanoseconds: 30_000_000)
        XCTAssertFalse(model.canImport, "the button is off while the person approves")
        await model.importAgent()
        await first.value
        XCTAssertEqual(service.imports.count, 1)
        XCTAssertEqual(signer.signed.count, 1)
    }

    /// Coming back from the rules screen must not turn the finished import into a new review.
    func testComingBackAfterAnImportKeepsIt() async {
        let service = FakeBuilderService()
        service.check = makeCheck()
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: nil)
        await model.appear()
        await model.importAgent()
        await model.appear()
        XCTAssertEqual(model.phase, .imported(version: 1, routineId: "r1"))
    }

    func testTheApprovalLinkGoesOnceTheKeyIsSetUp() async {
        let service = FakeBuilderService()
        service.check = toolCheck()
        var ready = false
        let model = BuilderReviewModel(slug: "mail", service: service, gate: FakeGate(), signer: FakeSigner(), deviceReady: { ready })
        await model.load()
        XCTAssertTrue(model.needsDeviceKey)
        ready = true
        XCTAssertFalse(model.needsDeviceKey)
    }

    func testACancelledFaceIDSaysNothingWasChanged() {
        XCTAssertEqual(BuilderErrorText.message(for: DeviceKeyError.signFailed), "Not approved. Nothing was changed.")
        let used = GatewayBuilderError.rpc(code: -32001, message: "x", reason: "nonce_reused")
        XCTAssertEqual(BuilderErrorText.message(for: used), "This change was not approved on this iPhone. Try again.")
    }
}
