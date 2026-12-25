import Foundation

// Why "New session" is off, in words a person can act on (plan 27.2, item 3). Nil when it is on.

enum NewSessionHint {
    static func disabledReason(isConnected: Bool) -> String? {
        isConnected ? nil : "Connect to a server first."
    }
}
