import XCTest
import ACPClient
@testable import ACPCode

// The refused-token line (FR-92 follow-up). The 401 and 403 detection is ReconnectPolicy.stopsRetrying, tested in
// ACPClient (ReconnectRetryTests). Here: the sentence, and that no other state shows it.

final class ConnectionRefusalBannerTests: XCTestCase {
    private struct OtherFailure: Error {}

    func testTheSentenceNamesTheFixAndTheRetry() {
        XCTAssertEqual(ConnectionRefusalCopy.sentence,
                       "The gateway refused this token. Check it in the server settings, then connect again.")
    }

    func testOnlyARefusedTokenShowsTheSentence() {
        XCTAssertFalse(ConnectionRefusalCopy.shows(.failed(OtherFailure())))
        XCTAssertFalse(ConnectionRefusalCopy.shows(.disconnected))
        XCTAssertFalse(ConnectionRefusalCopy.shows(.connecting))
        XCTAssertFalse(ConnectionRefusalCopy.shows(.connected))
    }
}
