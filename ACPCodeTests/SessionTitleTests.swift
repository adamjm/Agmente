import Foundation
import Testing
@testable import ACPCode

// Plan 27.2, item 2: one title rule for sessions outside a gateway, and the agent name for an unknown agent.

struct SessionTitleTests {
    @Test func firstNonEmptyLineIsTheTitle() {
        #expect(SessionTitle.fromFirstPrompt("\n  \nFix the login bug\nmore detail") == "Fix the login bug")
    }

    @Test func blankPromptHasNoTitle() {
        #expect(SessionTitle.fromFirstPrompt("   \n\t\n") == nil)
        #expect(SessionTitle.fromFirstPrompt("") == nil)
    }

    @Test func longLineIsCutToFiftyCharactersWithEllipsis() {
        let line = String(repeating: "a", count: 60)
        let title = SessionTitle.fromFirstPrompt(line)
        #expect(title == String(repeating: "a", count: 50) + "…")
    }

    @Test func exactlyFiftyCharactersIsKept() {
        let line = String(repeating: "b", count: 50)
        #expect(SessionTitle.fromFirstPrompt(line) == line)
    }

    @Test func ownTitleWins() {
        #expect(SessionTitle.display("Agent title", startedAt: Date()) == "Agent title")
    }

    @Test func blankOwnTitleFallsBackToUntitled() {
        #expect(SessionTitle.display("   ", startedAt: nil) == SessionTitle.untitled)
        #expect(SessionTitle.display(nil, startedAt: nil) == "New chat")
    }

    @Test func untitledWithTimeNamesTheTime() {
        let when = Date(timeIntervalSince1970: 1_700_000_000)
        let title = SessionTitle.display(nil, startedAt: when)
        #expect(title.hasPrefix("New chat, "))
        #expect(title.count > "New chat, ".count)
    }

    @Test func unknownAgentIsNamedAfterItsServer() {
        let server = AllSessionsServerInput(
            serverId: UUID(), serverName: "Studio Mac", agentName: nil,
            isCodex: false, isSelected: false, sessions: []
        )
        #expect(AllSessionsList.agentLabel(for: .unknown, server: server) == "Studio Mac")
    }

    @Test func knownAgentKeepsItsOwnName() {
        let server = AllSessionsServerInput(
            serverId: UUID(), serverName: "Studio Mac", agentName: "Claude Code",
            isCodex: false, isSelected: false, sessions: []
        )
        #expect(AllSessionsList.agentLabel(for: .claude, server: server) == "Claude Code")
    }

    private func stored(_ role: String, _ content: String) -> StoredMessageInfo {
        StoredMessageInfo(messageId: UUID(), role: role, content: content, createdAt: Date(), segmentsData: nil)
    }

    @Test func untitledSessionUsesItsFirstStoredPrompt() {
        let chat = [stored("assistant", "Hello"), stored("user", "Plan my week\nand my trip"), stored("user", "Later")]
        #expect(SessionTitle.fromStoredChat(chat) == "Plan my week")
    }

    @Test func storedChatWithoutAPromptGivesNoTitle() {
        #expect(SessionTitle.fromStoredChat([stored("assistant", "Hi")]) == nil)
        #expect(SessionTitle.fromStoredChat([stored("user", "   ")]) == nil)
        #expect(SessionTitle.fromStoredChat([]) == nil)
    }
}
