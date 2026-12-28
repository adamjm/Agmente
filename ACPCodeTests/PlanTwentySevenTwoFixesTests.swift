import Foundation
import XCTest
@testable import ACPCode

// Plan 27.2 fixes 3, 4 and 5: pairing steps, previews of files with no known type, and the builder's own project.
final class PlanTwentySevenTwoFixesTests: XCTestCase {
    // Fix 3: the pairing steps name the real command and each step.
    func testPairingStepsGiveTheRealCommandAndPlainSteps() {
        // The command of D-177 needs nothing filled in. The old form with a device id and --url is removed.
        XCTAssertEqual(PairingHelp.command, "acpcode-gateway pair")
        XCTAssertFalse(PairingHelp.steps.joined().contains("<"))
        // Pairing does the setup in one step, so the old config-entry and restart steps are gone (D-177).
        XCTAssertEqual(PairingHelp.steps.count, 3)
        XCTAssertTrue(PairingHelp.steps[0].hasPrefix("On your Mac, open Terminal and run this command"))
        XCTAssertTrue(PairingHelp.steps[1].hasPrefix("Tap Scan code"))
        XCTAssertTrue(PairingHelp.steps[2].contains("six digits"))
    }

    // Fix 4: a file with no known type opens as text when it is text, else no preview.
    func testAFileWithNoKnownTypeOpensAsTextWhenItIsText() {
        let makefile = Data("all:\n\tgo build ./...\n".utf8)
        let fallback = FilePreviewKind.fallback(for: makefile)
        XCTAssertEqual(fallback.kind, .text)
        XCTAssertEqual(fallback.text, "all:\n\tgo build ./...\n")
        XCTAssertEqual(FilePreviewKind.fallback(for: Data("MIT License\n".utf8)).kind, .text)
        XCTAssertEqual(FilePreviewKind.fallback(for: Data()).kind, .text, "an empty file is text")
    }

    func testAFileThatIsNotUTF8OrHasANulByteHasNoPreview() {
        let binary = FilePreviewKind.fallback(for: Data([0xFF, 0xFE, 0x00, 0x41]))
        XCTAssertEqual(binary.kind, .unsupported)
        XCTAssertNil(binary.text)
        XCTAssertEqual(FilePreviewKind.fallback(for: Data("abc\0def".utf8)).kind, .unsupported, "a NUL byte is binary")
    }

    func testTypesQuickLookShowsStayWithQuickLook() {
        XCTAssertTrue(FilePreviewKind.isQuickLookType(projectName: "scan.pdf", localName: "scan.pdf"))
        XCTAssertTrue(FilePreviewKind.isQuickLookType(projectName: "photo.PNG", localName: "photo.PNG"))
        XCTAssertFalse(FilePreviewKind.isQuickLookType(projectName: "Makefile", localName: "Makefile"))
        XCTAssertFalse(FilePreviewKind.isQuickLookType(projectName: ".gitignore", localName: ".gitignore"))
    }

    // Fix 5: the import bar is keyed by the builder's own project id, kept per server.
    func testTheBuilderProjectIsRememberedPerServer() {
        let defaults = UserDefaults(suiteName: "PlanTwentySevenTwoFixesTests.builder")!
        defaults.removePersistentDomain(forName: "PlanTwentySevenTwoFixesTests.builder")
        let server = UUID()
        XCTAssertNil(BuilderProjectMemory.projectId(serverId: server, defaults: defaults))
        BuilderProjectMemory.remember(projectId: "abc123def456", serverId: server, defaults: defaults)
        XCTAssertEqual(BuilderProjectMemory.projectId(serverId: server, defaults: defaults), "abc123def456")
        XCTAssertNil(BuilderProjectMemory.projectId(serverId: UUID(), defaults: defaults), "another server has none")
    }
}
