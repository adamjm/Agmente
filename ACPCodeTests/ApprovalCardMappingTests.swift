import Foundation
import Testing
import ACP
import ACPClient
@testable import ACPCode

/// A file edit that waits for an approval must render as a tool card with its buttons,
/// not as a file-changes summary row (which has no buttons).
struct ApprovalCardMappingTests {

    private func acpOptions() -> [ACPPermissionOption]? {
        let params: ACP.Value = .object([
            "toolCall": .object(["toolCallId": .string("t1"), "title": .string("Edit: Sources/A.swift")]),
            "options": .array([
                .object(["optionId": .string("allow"), "name": .string("Allow"), "kind": .string("allow_once")]),
                .object(["optionId": .string("reject"), "name": .string("Reject"), "kind": .string("reject_once")]),
            ]),
        ])
        return ACPPermissionRequestParser.parse(params: params)?.options
    }

    private func acpPendingEdit(output: String?) -> AssistantSegment {
        AssistantSegment(
            kind: .toolCall,
            text: "Edit: Sources/A.swift",
            toolCall: ToolCallDisplay(
                toolCallId: "tc-pending",
                title: "Edit: Sources/A.swift",
                kind: "edit",
                status: "awaiting_permission",
                output: output,
                permissionOptions: acpOptions(),
                acpPermissionRequestId: .string("acpcode-perm-1")
            )
        )
    }

    private func codexPendingEdit(output: String?) -> AssistantSegment {
        AssistantSegment(
            kind: .toolCall,
            text: "Edit: Sources/A.swift",
            toolCall: ToolCallDisplay(
                toolCallId: "codex-pending",
                title: "Edit: Sources/A.swift",
                kind: "file",
                status: "awaiting_permission",
                output: output,
                approvalRequestId: .int(7)
            )
        )
    }

    private func answeredEdit(path: String, output: String) -> AssistantSegment {
        AssistantSegment(
            kind: .toolCall,
            text: "Edit: \(path)",
            toolCall: ToolCallDisplay(
                toolCallId: "tc-\(path)",
                title: "Edit: \(path)",
                kind: "edit",
                status: "completed",
                output: output
            )
        )
    }

    private func message(_ segments: [AssistantSegment]) -> ChatMessage {
        ChatMessage(role: .assistant, content: "", isStreaming: false, segments: segments)
    }

    private func toolCallEntries(_ entries: [ChatEntry]) -> [ChatEntry] {
        entries.filter { $0.kind == .toolCall }
    }

    private func fileChangeEntries(_ entries: [ChatEntry]) -> [ChatEntry] {
        entries.filter { $0.kind == .fileChanges }
    }

    @Test func acpPendingEditWithOutputRendersAsToolCardWithOptions() {
        let segment = acpPendingEdit(output: "@@ -1 +1 @@\n-old\n+new")
        let entries = ChatEntryMapper().entries(from: [message([segment])])

        let tools = toolCallEntries(entries)
        #expect(tools.count == 1)
        #expect(tools.first?.segment?.toolCall?.permissionOptions?.isEmpty == false)
        #expect(tools.first?.segment?.toolCall?.acpPermissionRequestId != nil)
        #expect(fileChangeEntries(entries).isEmpty)
    }

    @Test func acpPendingEditWithoutOutputRendersAsToolCardWithOptions() {
        let segment = acpPendingEdit(output: nil)
        let entries = ChatEntryMapper().entries(from: [message([segment])])

        let tools = toolCallEntries(entries)
        #expect(tools.count == 1)
        #expect(tools.first?.segment?.toolCall?.permissionOptions?.isEmpty == false)
        #expect(fileChangeEntries(entries).isEmpty)
    }

    @Test func codexPendingEditWithOutputRendersAsToolCardWithApproval() {
        let segment = codexPendingEdit(output: "@@ -1 +1 @@\n-old\n+new")
        let entries = ChatEntryMapper().entries(from: [message([segment])])

        let tools = toolCallEntries(entries)
        #expect(tools.count == 1)
        #expect(tools.first?.segment?.toolCall?.approvalRequestId == .int(7))
        #expect(fileChangeEntries(entries).isEmpty)
    }

    @Test func codexPendingEditWithoutOutputRendersAsToolCardWithApproval() {
        let segment = codexPendingEdit(output: nil)
        let entries = ChatEntryMapper().entries(from: [message([segment])])

        let tools = toolCallEntries(entries)
        #expect(tools.count == 1)
        #expect(tools.first?.segment?.toolCall?.approvalRequestId == .int(7))
        #expect(fileChangeEntries(entries).isEmpty)
    }

    @Test func answeredEditWithOutputRendersAsFileChangesOnly() {
        let segment = answeredEdit(path: "Sources/A.swift", output: "@@ -1 +1 @@\n-old\n+new")
        let entries = ChatEntryMapper().entries(from: [message([segment])])

        #expect(fileChangeEntries(entries).count == 1)
        #expect(toolCallEntries(entries).isEmpty)
    }

    /// The same mapper (and so the same segment memo) sees the edit before and after the answer.
    @Test func answeredApprovalMovesFromTheCardToTheFileChangesRow() {
        let mapper = ChatEntryMapper()
        var segment = acpPendingEdit(output: "@@ -1 +1 @@\n-old\n+new")
        var message = message([segment])
        #expect(fileChangeEntries(mapper.entries(from: [message])).isEmpty)

        segment.toolCall?.permissionOptions = nil
        segment.toolCall?.acpPermissionRequestId = nil
        segment.toolCall?.status = "completed"
        message.segments = [segment]
        let entries = mapper.entries(from: [message])
        #expect(toolCallEntries(entries).isEmpty)
        #expect(fileChangeEntries(entries).first?.fileChanges.map(\.path) == ["Sources/A.swift"])
    }

    @Test func pendingAndCompletedEditsInOneMessageSplitCorrectly() {
        let pending = acpPendingEdit(output: nil)
        let completed = answeredEdit(path: "Sources/B.swift", output: "@@ -1 +1 @@\n-old\n+new")
        let entries = ChatEntryMapper().entries(from: [message([pending, completed])])

        let tools = toolCallEntries(entries)
        #expect(tools.count == 1)
        #expect(tools.first?.segment?.toolCall?.permissionOptions?.isEmpty == false)

        let summaries = fileChangeEntries(entries)
        #expect(summaries.count == 1)
        #expect(summaries.first?.fileChanges.map(\.path) == ["Sources/B.swift"])
    }

    @Test func fileChangesEntriesDifferingOnlyInDiffAreNotEqual() {
        let messageId = UUID(uuidString: "EEEEEEEE-EEEE-EEEE-EEEE-EEEEEEEEEEEE")!
        let before = FileChangeSummaryItem(
            id: "tc-1", title: "Edit: Sources/A.swift", path: "Sources/A.swift",
            verb: "Edit", status: "completed", diff: "@@ -1 +1 @@\n-old\n+first"
        )
        let after = FileChangeSummaryItem(
            id: "tc-1", title: "Edit: Sources/A.swift", path: "Sources/A.swift",
            verb: "Edit", status: "completed", diff: "@@ -1 +1 @@\n-old\n+second"
        )

        let a = ChatEntry.fileChanges(messageId: messageId, items: [before])
        let b = ChatEntry.fileChanges(messageId: messageId, items: [after])

        #expect(a != b)
        #expect(a.contentHash != b.contentHash)
    }
}
