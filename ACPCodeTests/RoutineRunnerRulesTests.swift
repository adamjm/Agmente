import Testing
import ACPClient
@testable import ACPCode

// The agent of a routine (simplify 5): a runner with shell commands is never offered, and a routine that already
// uses one says so and keeps it until the person picks another.
struct RoutineRunnerRulesTests {
    private let omp = GatewayRunner(id: "omp", name: "Assistant")
    private let shell = GatewayRunner(id: "omp-shell", name: "Assistant (shell)", shellOf: "omp")
    private let claude = GatewayRunner(id: "claude", name: "Claude")

    @Test func theShellRunnerIsNotOffered() {
        #expect(RoutineRunnerRules.choices([omp, shell, claude], current: nil).map(\.id) == ["omp", "claude"])
        #expect(RoutineRunnerRules.choices([omp, shell, claude], current: "omp").map(\.id) == ["omp", "claude"])
    }

    /// The menu must show what the routine runs on, and offer the way back to the runner without shell.
    @Test func aRoutineOnTheShellRunnerShowsItBesideTheOthers() {
        #expect(RoutineRunnerRules.choices([omp, shell, claude], current: "omp-shell").map(\.id) == ["omp", "claude", "omp-shell"])
        #expect(RoutineRunnerRules.choices([omp, shell], current: "omp-shell").map(\.id) == ["omp", "omp-shell"])
    }

    @Test func reviewLineStaysWhileTheShellAgentIsSet() {
        #expect(RoutineRunnerRules.showsReviewLine(current: "omp-shell", shellId: "omp-shell"))
        #expect(!RoutineRunnerRules.showsReviewLine(current: "omp", shellId: "omp-shell"))
        #expect(!RoutineRunnerRules.showsReviewLine(current: "omp-shell", shellId: nil))
    }
}
