import Foundation
import Network
import Security
import Testing
@testable import ACPCode

struct ConnectFailureTextTests {
    @Test func aServerWithoutEncryptionIsExplained() {
        let text = ConnectFailureText.sentence(label: "Mac", error: NWError.tls(errSSLPeerProtocolVersion))
        #expect(text.hasPrefix("Mac answered without encryption."))
        #expect(text.contains("Local only"))
    }

    @Test func anyOtherFailureKeepsItsOwnText() {
        let error = NWError.posix(.ECONNREFUSED)
        #expect(ConnectFailureText.sentence(label: "Mac", error: error) == "Unable to reach Mac: \(error.localizedDescription)")
    }
}
