import XCTest
@testable import ACPCode

// Ids of gateway history rows (goals plan 23.5). The same seed gives the same id; a different seed a different one.

final class DeterministicMessageIDTests: XCTestCase {
    func testTheSameSeedGivesTheSameIdAndADifferentSeedADifferentOne() {
        XCTAssertEqual(DeterministicMessageID.make(seed: "sess-1#4/1"), DeterministicMessageID.make(seed: "sess-1#4/1"))
        XCTAssertNotEqual(DeterministicMessageID.make(seed: "sess-1#4/1"), DeterministicMessageID.make(seed: "sess-1#4/2"))
        XCTAssertNotEqual(DeterministicMessageID.make(seed: "sess-1#4/1"), DeterministicMessageID.make(seed: "sess-2#4/1"))
    }

    func testTheIdIsAVersionFiveUUID() {
        let text = DeterministicMessageID.make(seed: "sess-1#4/1").uuidString
        // The third group starts with 5 (version) and the fourth with 8, 9, A or B (variant).
        let groups = text.split(separator: "-")
        XCTAssertEqual(groups.count, 5)
        XCTAssertEqual(groups[2].first, "5")
        XCTAssertTrue(["8", "9", "A", "B"].contains(String(groups[3].first ?? "0")))
    }
}
