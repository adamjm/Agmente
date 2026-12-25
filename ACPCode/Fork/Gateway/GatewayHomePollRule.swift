import Foundation

// When the gateway home refreshes itself (goals plan 23.5, part F). The poll runs only while the app is active,
// and a return to the foreground starts it again, so the first refresh happens at once.
enum GatewayHomePollRule {
    static let intervalNanoseconds: UInt64 = 15_000_000_000

    /// The key of the refresh task. A change of foreground state restarts the task.
    static func taskKey(base: String, isActive: Bool) -> String {
        "\(base)|\(isActive ? "active" : "background")"
    }
}
