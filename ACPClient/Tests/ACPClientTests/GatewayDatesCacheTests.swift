import XCTest
@testable import ACPClient

/// D-132: `GatewayDates.parse` keeps a bounded cache of parsed texts. The cache must give the same dates as a fresh
/// formatter, remember unparsable texts, stay within its cap, and be safe to use from many threads.
final class GatewayDatesCacheTests: XCTestCase {
    private func reference(_ text: String) -> Date? {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.date(from: text)
    }

    func testTheGatewaysMillisecondFormatGivesTheSameDateFirstAndFromTheCache() {
        for text in ["2026-11-05T12:34:51.638Z", "2026-01-01T00:00:00.000Z", "1999-12-31T23:59:59.999Z", "2026-11-05T12:34:51.638+01:00"] {
            let first = GatewayDates.parse(text)
            let second = GatewayDates.parse(text)
            XCTAssertNotNil(first, text)
            XCTAssertEqual(first, second, text)
            XCTAssertEqual(first, reference(text), text)
        }
        XCTAssertEqual(GatewayDates.parse("2026-11-05T12:34:51.638Z")?.timeIntervalSince1970 ?? 0, 1_793_882_091.638, accuracy: 0.001)
    }

    func testOtherFormatsFallBackToTheFormatterAndStayNilWhenItRefusesThem() {
        for text in ["2026-11-05T12:34:51Z", "yesterday", "", "2026-13-45T99:99:99.000Z", "2026-11-05"] {
            XCTAssertEqual(GatewayDates.parse(text), reference(text), text)
            XCTAssertEqual(GatewayDates.parse(text), reference(text), "again, from the cache: \(text)")
        }
        XCTAssertNil(GatewayDates.parse("yesterday"))
        XCTAssertNil(GatewayDates.parse("2026-11-05T12:34:51Z"), "no milliseconds: not the gateway's format")
    }

    func testTheCacheNeverHoldsMoreThanItsCap() {
        for i in 0..<(GatewayDates.maxCachedDates + 700) {
            let text = String(format: "2026-11-05T12:%02d:%02d.%03dZ", (i / 1000) % 60, (i / 10) % 60, i % 1000)
            _ = GatewayDates.parse(text + "#\(i)") // distinct, unparsable texts: each is remembered once
            XCTAssertLessThanOrEqual(GatewayDates.cachedCount, GatewayDates.maxCachedDates)
        }
        XCTAssertEqual(GatewayDates.parse("2026-11-05T12:34:51.638Z"), reference("2026-11-05T12:34:51.638Z"), "still correct after a reset")
    }

    func testManyThreadsParsingTheSameAndDifferentTextsGetTheReferenceDates() {
        let texts = (0..<64).map { String(format: "2026-11-05T12:%02d:%02d.%03dZ", $0 % 60, ($0 * 7) % 60, ($0 * 13) % 1000) } + ["nope"]
        let expected = texts.map(reference)
        let lock = NSLock()
        var failures = 0
        DispatchQueue.concurrentPerform(iterations: 800) { i in
            let index = i % texts.count
            if GatewayDates.parse(texts[index]) != expected[index] {
                lock.lock(); failures += 1; lock.unlock()
            }
        }
        XCTAssertEqual(failures, 0)
    }

    func testASessionsLastActivityDateUsesTheCache() {
        let session = GatewaySession(sessionId: "a", projectId: "p", title: nil, status: .idle, lastActivity: "2026-11-05T12:34:51.638Z", headSeq: 0, unread: 0)
        XCTAssertEqual(session.lastActivityDate, reference("2026-11-05T12:34:51.638Z"))
        XCTAssertEqual(session.lastActivityDate, session.lastActivityDate)
    }
}
