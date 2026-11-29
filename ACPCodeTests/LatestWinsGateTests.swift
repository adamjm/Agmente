import XCTest
@testable import ACPCode

/// P2.1 of docs/design/text-performance-plan.md.
final class LatestWinsGateTests: XCTestCase {
    func testOnlyTheNewestTicketIsCurrent() {
        let gate = LatestWinsGate()
        let first = gate.begin()
        XCTAssertTrue(gate.isCurrent(first))
        let second = gate.begin()
        XCTAssertFalse(gate.isCurrent(first))
        XCTAssertTrue(gate.isCurrent(second))
    }

    func testBurstLeavesExactlyOneCurrentTicket() {
        let gate = LatestWinsGate()
        let tickets = (0..<1_000).map { _ in gate.begin() }
        XCTAssertEqual(tickets.filter(gate.isCurrent).count, 1)
        XCTAssertTrue(gate.isCurrent(tickets.last!))
    }

    func testConcurrentBeginsGiveUniqueTickets() {
        let gate = LatestWinsGate()
        let lock = NSLock()
        var seen = Set<Int>()
        DispatchQueue.concurrentPerform(iterations: 2_000) { _ in
            let ticket = gate.begin()
            lock.lock(); seen.insert(ticket); lock.unlock()
        }
        XCTAssertEqual(seen.count, 2_000)
    }
}
