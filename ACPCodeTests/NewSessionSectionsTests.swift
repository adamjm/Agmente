import SwiftUI
import Testing
import ACPClient
@testable import ACPCode

// The shared New Session sections and the compact bottom bar (plan 27.2, items 8 and 9).
struct NewSessionSectionsTests {
    private func runner(_ id: String, proxy: Bool) -> GatewayRunner {
        GatewayRunner(id: id, name: id, isolation: nil, productivity: false, mcpProxy: proxy)
    }

    @Test func reviewLineNamesToolRulesOnlyForAProxyRunner() {
        #expect(NewSessionCopy.mcpReviewLine(runnerHasProxy: true) == "Tools you have not reviewed ask you first.")
        #expect(NewSessionCopy.mcpReviewLine(runnerHasProxy: false)
            == "This agent gets the servers directly, so tool choices do not apply.")
    }

    @Test func proxyFlagFollowsTheChosenRunner() {
        let runners = [runner("omp", proxy: true), runner("claude", proxy: false)]
        #expect(NewSessionCopy.runnerHasProxy(runners, id: "omp"))
        #expect(!NewSessionCopy.runnerHasProxy(runners, id: "claude"))
        #expect(!NewSessionCopy.runnerHasProxy(runners, id: "unknown"))
        #expect(!NewSessionCopy.runnerHasProxy(runners, id: nil))
    }

    @Test func theIsolationOfTheChosenAgentIsNamed() {
        let runners = [GatewayRunner(id: "bob", name: "Bob", isolation: "sandbox"), GatewayRunner(id: "old", name: "Old")]
        #expect(NewSessionCopy.isolationLine(runners, id: "bob") == "Bob: Sandbox.")
        #expect(NewSessionCopy.isolationLine(runners, id: "old") == nil)
        #expect(NewSessionCopy.isolationLine(runners, id: nil) == nil)
    }

    @Test func gatewayMCPFooterUsesTheRunnerRule() {
        #expect(GatewayMCPCopy.footer(runnerHasProxy: true).hasSuffix("Tools you have not reviewed ask you first."))
        #expect(GatewayMCPCopy.footer(runnerHasProxy: false).hasSuffix("so tool choices do not apply."))
    }

    @Test func compactBarIsOneRowOfAboutFiftySixPoints() {
        // 4 pt padding, a 44 pt button, 4 pt padding and the 1 pt rule above.
        let height = ForkBar.verticalPadding(.compact) * 2 + ForkBar.buttonMinHeight(.compact) + 1
        #expect(height <= 56)
        #expect(ForkBar.buttonMinHeight(.regular) == 48)
        #expect(ForkBar.verticalPadding(.regular) == ForkSpacing.s12)
    }
}
