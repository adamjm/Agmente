import Testing
@testable import ACPCode

// Plan 27.2 fix 1: the shell agent of a routine is named, and choosing it asks before anything is saved.
struct RoutineRunnerRulesTests {
    @Test func shellAgentIsLabelledAndOthersAreNot() {
        #expect(RoutineRunnerRules.label(name: "Shell", id: "omp-shell", shellId: "omp-shell") == "Shell, can run commands")
        #expect(RoutineRunnerRules.label(name: "Agent", id: "omp", shellId: "omp-shell") == "Agent")
        #expect(RoutineRunnerRules.label(name: "Agent", id: "omp", shellId: nil) == "Agent")
    }

    @Test func choosingTheShellAgentAsksFirst() {
        #expect(RoutineRunnerRules.action(chosen: "omp-shell", current: "omp", shellId: "omp-shell") == .confirm)
        #expect(RoutineRunnerRules.action(chosen: "omp-shell", current: nil, shellId: "omp-shell") == .confirm)
    }

    @Test func choosingAnyOtherAgentSavesAtOnce() {
        #expect(RoutineRunnerRules.action(chosen: "omp", current: "omp-shell", shellId: "omp-shell") == .save)
        #expect(RoutineRunnerRules.action(chosen: "claude", current: nil, shellId: "omp-shell") == .save)
    }

    @Test func theAgentAlreadySetChangesNothing() {
        #expect(RoutineRunnerRules.action(chosen: "omp-shell", current: "omp-shell", shellId: "omp-shell") == .unchanged)
    }

    @Test func reviewLineStaysWhileTheShellAgentIsSet() {
        #expect(RoutineRunnerRules.showsReviewLine(current: "omp-shell", shellId: "omp-shell"))
        #expect(!RoutineRunnerRules.showsReviewLine(current: "omp", shellId: "omp-shell"))
        #expect(!RoutineRunnerRules.showsReviewLine(current: "omp-shell", shellId: nil))
    }

    @Test func confirmationWordsAreTheAgreedOnes() {
        #expect(RoutineRunnerRules.confirmText
            == "This routine will be able to run commands on your Mac without asking. Rehearsals run without them.")
        #expect(RoutineRunnerRules.useButton == "Use it")
    }
}
