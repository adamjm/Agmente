import Foundation

// The agent choice of a routine (plan 27.2 fix 1). The agent that can run shell commands is never picked
// silently: it is named as such, and choosing it asks once.
enum RoutineRunnerRules {
    static let confirmTitle = "Let this routine run commands?"
    static let confirmText = "This routine will be able to run commands on your Mac without asking. Rehearsals run without them."
    static let useButton = "Use it"
    static let reviewLine = "This routine can run commands on your Mac without asking."
    static let commandsSuffix = ", can run commands"

    enum Action: Equatable {
        /// Save the agent at once.
        case save
        /// Ask first: the agent can run commands and the routine did not already use it.
        case confirm
        /// Nothing to do: the agent is already the routine's.
        case unchanged
    }

    /// What choosing `chosen` does, given the routine's current agent and the workspace's shell agent.
    static func action(chosen: String, current: String?, shellId: String?) -> Action {
        if chosen == current { return .unchanged }
        if let shellId, chosen == shellId { return .confirm }
        return .save
    }

    /// The menu label of an agent: its name, plus the commands note for the shell agent.
    static func label(name: String, id: String, shellId: String?) -> String {
        id == shellId ? name + commandsSuffix : name
    }

    /// True while the routine's agent is the shell agent: the review keeps its line visible.
    static func showsReviewLine(current: String?, shellId: String?) -> Bool {
        guard let current, let shellId else { return false }
        return current == shellId
    }
}
