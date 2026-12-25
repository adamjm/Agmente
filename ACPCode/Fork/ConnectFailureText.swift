import Foundation
import Network
import Security

/// What Add Server says when the first connection fails.
enum ConnectFailureText {
    static func sentence(label: String, error: Error) -> String {
        if case .tls(let status)? = error as? NWError, status == errSSLPeerProtocolVersion {
            return "\(label) answered without encryption. If it is on your own network, open Advanced, turn on Local only and choose ws. Otherwise check the address."
        }
        return "Unable to reach \(label): \(error.localizedDescription)"
    }
}
