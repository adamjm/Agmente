import Foundation
import CryptoKit

// Ids for the rows of a gateway session's history (goals plan 23.5, "Load earlier"). A message or segment built from
// a gateway event takes its id from the session and the event's seq, so a reload of the same events rebuilds the
// same rows with the same ids, and the list keeps the place the person was reading. Everywhere else ids stay random.

enum DeterministicMessageID {
    /// A UUID made from SHA-256 of `seed`, with the version and variant bits set as for a name-based UUID.
    static func make(seed: String) -> UUID {
        var bytes = Array(SHA256.hash(data: Data(seed.utf8)).prefix(16))
        bytes[6] = (bytes[6] & 0x0F) | 0x50
        bytes[8] = (bytes[8] & 0x3F) | 0x80
        return UUID(uuid: (bytes[0], bytes[1], bytes[2], bytes[3], bytes[4], bytes[5], bytes[6], bytes[7],
                           bytes[8], bytes[9], bytes[10], bytes[11], bytes[12], bytes[13], bytes[14], bytes[15]))
    }
}
