import Foundation
import ACPClient

// The agent choice of a routine (simplify 5). A runner with shell commands is never offered. A routine that already
// uses one shows it, says so, and keeps it until the person picks another.
enum RoutineRunnerRules {
    static let reviewLine = "This routine can run commands on your Mac without asking."

    /// What the agent menu lists: the agents, and the routine's own runner when it is one with shell commands.
    static func choices(_ runners: [GatewayRunner], current: String?) -> [GatewayRunner] {
        runners.filter { $0.shellOf == nil } + runners.filter { $0.shellOf != nil && $0.id == current }
    }

    /// True while the routine's agent is the shell agent: the review keeps its line visible.
    static func showsReviewLine(current: String?, shellId: String?) -> Bool {
        guard let current, let shellId else { return false }
        return current == shellId
    }
}
