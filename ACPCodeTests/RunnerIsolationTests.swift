import XCTest
import ACPClient
@testable import ACPClient
@testable import ACPCode

final class RunnerIsolationTests: XCTestCase {
    func testWordsForEachLevel() {
        XCTAssertEqual(GatewayIsolationLevel(wire: "none")?.label, "No isolation: runs as you on the computer")
        XCTAssertEqual(GatewayIsolationLevel(wire: "sandbox")?.label, "Sandbox")
        XCTAssertEqual(GatewayIsolationLevel(wire: "container")?.label, "Container")
        XCTAssertEqual(GatewayIsolationLevel(wire: "vm")?.label, "Virtual machine")
    }

    func testUnknownOrAbsentLevelShowsNothing() {
        XCTAssertNil(GatewayIsolationLevel(wire: "unknown"))
        XCTAssertNil(GatewayIsolationLevel(wire: nil))
        XCTAssertNil(GatewayIsolationLevel(wire: "something-new"))
    }

    func testNoteOnlyWhenKnownLevelsDiffer() {
        XCTAssertNil(GatewayRunnerIsolation.projectNote(levels: [.sandbox]))
        XCTAssertNil(GatewayRunnerIsolation.projectNote(levels: [.sandbox, nil]))
        XCTAssertNil(GatewayRunnerIsolation.projectNote(levels: [.vm, .vm]))
        XCTAssertEqual(GatewayRunnerIsolation.projectNote(levels: [.sandbox, .container]), GatewayRunnerIsolation.sharedFilesNote)
    }

    func testWeakestLevelSetsTheProtection() {
        XCTAssertEqual(GatewayRunnerIsolation.weakest([.vm, .unisolated, .sandbox]), .unisolated)
        XCTAssertNil(GatewayRunnerIsolation.weakest([nil]))
    }

    func testHarnessNotProvedGetsAPlainSentence() {
        XCTAssertEqual(GatewayHarnessText.plain(reason: "harness_not_proved"), "This agent has not passed its safety check on the computer yet.")
        XCTAssertNil(GatewayHarnessText.plain(reason: "other"))
    }

    func testSingleRunnerKeepsItsLevel() {
        let runner = GatewayRunner(id: "bob", name: "Bob", isolation: "sandbox")
        XCTAssertEqual(GatewayIsolationLevel(wire: runner.isolation)?.label, "Sandbox")
    }
}
