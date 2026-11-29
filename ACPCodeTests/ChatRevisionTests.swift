import ACP
import ACPClient
import XCTest
@testable import ACPCode

/// P2.2 of docs/design/text-performance-plan.md: `chatRevision` changes on every write to `chatMessages`, so a transcript
/// view that compares revisions instead of arrays can never show stale text.
@MainActor
final class ChatRevisionTests: XCTestCase {
    private let serverId = UUID()
    private let sessionId = "rev-session"

    private func makeViewModel() -> ACPSessionViewModel {
        let viewModel = ACPSessionViewModel(dependencies: ACPSessionViewModel.Dependencies(
            getService: { nil },
            append: { _ in },
            logWire: { _, _ in }
        ))
        viewModel.setSessionContext(serverId: serverId, sessionId: sessionId)
        return viewModel
    }

    /// Runs `action` and asserts that it changed the messages and that the revision moved with them.
    private func assertBumps(
        _ viewModel: ACPSessionViewModel,
        _ name: String,
        file: StaticString = #filePath,
        line: UInt = #line,
        _ action: () -> Void
    ) {
        let beforeRevision = viewModel.chatRevision
        let beforeMessages = viewModel.chatMessages
        action()
        XCTAssertNotEqual(viewModel.chatMessages, beforeMessages, "\(name): the step must change the messages for this test to mean anything", file: file, line: line)
        XCTAssertNotEqual(viewModel.chatRevision, beforeRevision, "\(name): chatMessages changed but chatRevision did not", file: file, line: line)
    }

    private func update(_ kind: String, _ fields: [String: ACP.Value]) -> ACP.Value {
        var update: [String: ACP.Value] = ["sessionUpdate": .string(kind)]
        for (key, value) in fields { update[key] = value }
        return .object(["sessionId": .string(sessionId), "update": .object(update)])
    }

    private func send(_ viewModel: ACPSessionViewModel, _ kind: String, _ fields: [String: ACP.Value]) {
        viewModel.handleChatUpdate(update(kind, fields), activeSessionId: sessionId, serverId: serverId)
    }

    private func text(_ value: String) -> ACP.Value {
        .object(["type": .string("text"), "text": .string(value)])
    }

    // MARK: every mutator

    func testComposerHelpersBumpTheRevision() {
        let viewModel = makeViewModel()
        assertBumps(viewModel, "addUserMessage") { viewModel.addUserMessage(content: "hi", images: []) }
        assertBumps(viewModel, "addAssistantMessage") { viewModel.addAssistantMessage("hello") }
        assertBumps(viewModel, "addSystemMessage") { viewModel.addSystemMessage("note") }
        assertBumps(viewModel, "addSystemErrorMessage") { viewModel.addSystemErrorMessage("boom") }
        assertBumps(viewModel, "addAssistantSegments") {
            viewModel.addAssistantSegments([AssistantSegment(kind: .message, text: "segment")])
        }
    }

    func testStreamingMutatorsBumpTheRevision() {
        let viewModel = makeViewModel()
        assertBumps(viewModel, "startNewStreamingResponse") { viewModel.startNewStreamingResponse() }
        assertBumps(viewModel, "appendAssistantText(.message)") { viewModel.appendAssistantText("one ", kind: .message) }
        assertBumps(viewModel, "appendAssistantText append in place") { viewModel.appendAssistantText("two", kind: .message) }
        assertBumps(viewModel, "appendAssistantText(.thought)") { viewModel.appendAssistantText("hmm", kind: .thought) }
        assertBumps(viewModel, "appendMedia") {
            viewModel.appendMedia(ForkMediaItem(content: .placeholder(title: "img", detail: "d")))
        }
        assertBumps(viewModel, "completePlanItem") { viewModel.completePlanItem(id: nil, text: "plan") }
        assertBumps(viewModel, "completePlanItem replace in place") { viewModel.completePlanItem(id: nil, text: "plan v2") }
        assertBumps(viewModel, "finishStreamingMessage") { viewModel.finishStreamingMessage() }
    }

    func testAbandonStreamingMessageBumpsTheRevision() {
        let viewModel = makeViewModel()
        viewModel.startNewStreamingResponse()
        assertBumps(viewModel, "abandonStreamingMessage removes the empty row") { viewModel.abandonStreamingMessage() }

        viewModel.startNewStreamingResponse()
        viewModel.appendAssistantText("kept", kind: .message)
        assertBumps(viewModel, "abandonStreamingMessage keeps a non-empty row") { viewModel.abandonStreamingMessage() }
    }

    func testBindStreamingAssistantMessageBumpsTheRevision() {
        let viewModel = makeViewModel()
        viewModel.startNewStreamingResponse()
        assertBumps(viewModel, "bindStreamingAssistantMessage(nil)") { viewModel.bindStreamingAssistantMessage(to: nil) }
    }

    func testSessionUpdateEventsBumpTheRevision() {
        let viewModel = makeViewModel()
        assertBumps(viewModel, "agent_message_chunk") { send(viewModel, "agent_message_chunk", ["content": text("answer")]) }
        assertBumps(viewModel, "agent_thought_chunk") { send(viewModel, "agent_thought_chunk", ["content": text("thinking")]) }
        assertBumps(viewModel, "tool_call") {
            send(viewModel, "tool_call", [
                "toolCallId": .string("t1"), "title": .string("Read: a.swift"), "kind": .string("read"), "status": .string("pending"),
            ])
        }
        assertBumps(viewModel, "tool_call_update") {
            send(viewModel, "tool_call_update", ["toolCallId": .string("t1"), "status": .string("completed")])
        }
        assertBumps(viewModel, "upsertToolCallFromAppServer output") {
            viewModel.upsertToolCallFromAppServer(toolCallId: "t1", title: nil, kind: nil, status: nil, output: "file contents")
        }
    }

    func testUserChunkBumpsTheRevision() {
        let viewModel = makeViewModel()
        assertBumps(viewModel, "user_message_chunk starts a user row") { send(viewModel, "user_message_chunk", ["content": text("hello")]) }
        assertBumps(viewModel, "user_message_chunk appends to the user row") { send(viewModel, "user_message_chunk", ["content": text(" world")]) }
    }

    func testPermissionAndApprovalUpdatesBumpTheRevision() {
        let viewModel = makeViewModel()
        viewModel.startNewStreamingResponse()
        send(viewModel, "tool_call", ["toolCallId": .string("t1"), "title": .string("Run: ls"), "kind": .string("execute"), "status": .string("pending")])

        let request = ACP.AnyRequest(
            id: .string("req-1"),
            method: "session/request_permission",
            params: .object([
                "sessionId": .string(sessionId),
                "toolCall": .object(["toolCallId": .string("t1"), "title": .string("Run: ls"), "kind": .string("execute")]),
                "options": .array([.object(["optionId": .string("allow"), "name": .string("Allow"), "kind": .string("allow_once")])]),
            ])
        )
        assertBumps(viewModel, "handlePermissionRequest") { viewModel.handlePermissionRequest(request) }
        assertBumps(viewModel, "dismissPermissionRequest") { viewModel.dismissPermissionRequest(id: .string("req-1")) }

        let approvalId = JSONRPCID.string("approval-1")
        assertBumps(viewModel, "updateToolCallWithApproval") {
            viewModel.updateToolCallWithApproval(
                toolCallId: "t1", title: "Run: ls", kind: "execute", requestId: approvalId,
                approvalKind: "command", reason: "needs it", command: "ls", cwd: "/tmp"
            )
        }
        assertBumps(viewModel, "clearApprovalRequest") { viewModel.clearApprovalRequest(approvalId) }
    }

    func testWholeArrayWritesBumpTheRevision() {
        let viewModel = makeViewModel()
        let first = ChatMessage(role: .user, content: "a", isStreaming: false)
        assertBumps(viewModel, "setChatMessages") { viewModel.setChatMessages([first]) }

        assertBumps(viewModel, "resetChatState") { viewModel.resetChatState() }
    }

    func testLoadChatStateBumpsTheRevision() {
        let viewModel = makeViewModel()
        let delegate = CacheStub()
        viewModel.cacheDelegate = delegate
        delegate.cached = [ChatMessage(role: .assistant, content: "from cache", isStreaming: false)]
        assertBumps(viewModel, "loadChatState from cache") {
            viewModel.loadChatState(serverId: serverId, sessionId: sessionId, canLoadFromStorage: false)
        }
    }

    // MARK: what must not move

    func testRevisionIsStableWithoutWrites() {
        let viewModel = makeViewModel()
        viewModel.addUserMessage(content: "hi", images: [])
        let revision = viewModel.chatRevision
        _ = viewModel.chatMessages.count
        _ = viewModel.chatMessages.last?.content
        // An update for another session is ignored and must not look like a change.
        viewModel.handleChatUpdate(
            .object(["sessionId": .string("other"), "update": .object(["sessionUpdate": .string("agent_message_chunk"), "content": text("x")])]),
            activeSessionId: sessionId,
            serverId: serverId
        )
        XCTAssertEqual(viewModel.chatRevision, revision)
    }

    func testRevisionsAreUniqueAcrossViewModels() {
        let first = makeViewModel()
        let second = makeViewModel()
        XCTAssertNotEqual(first.chatRevision, second.chatRevision)
        first.addUserMessage(content: "a", images: [])
        second.addUserMessage(content: "a", images: [])
        XCTAssertNotEqual(first.chatRevision, second.chatRevision, "two sessions with equal content must still have different revisions")
    }

    func testRevisionMovesForward() {
        let viewModel = makeViewModel()
        var last = viewModel.chatRevision
        for index in 0..<20 {
            viewModel.appendAssistantText("t\(index)", kind: .message)
            XCTAssertGreaterThan(viewModel.chatRevision, last)
            last = viewModel.chatRevision
        }
    }

    // MARK: the container's decision

    func testSameRevisionSkipsRenderWithoutReadingTheMessages() {
        var arraysRead = 0
        let render = ChatTranscriptRenderDecision.shouldRender(
            hasRendered: true,
            revision: 7,
            lastRevision: 7,
            messages: { arraysRead += 1; return [] }(),
            lastMessages: { arraysRead += 1; return [] }()
        )
        XCTAssertFalse(render)
        XCTAssertEqual(arraysRead, 0, "the revision path must not touch the arrays")
    }

    func testNewRevisionRendersEvenWhenContentIsIdentical() {
        let messages = [ChatMessage(role: .user, content: "same", isStreaming: false)]
        let render = ChatTranscriptRenderDecision.shouldRender(
            hasRendered: true,
            revision: 8,
            lastRevision: 7,
            messages: messages,
            lastMessages: messages
        )
        XCTAssertTrue(render, "a new revision always renders, so a missed content difference can never be hidden")
    }

    func testFirstUpdateAlwaysRenders() {
        XCTAssertTrue(ChatTranscriptRenderDecision.shouldRender(hasRendered: false, revision: 1, lastRevision: 1, messages: [], lastMessages: []))
        XCTAssertTrue(ChatTranscriptRenderDecision.shouldRender(hasRendered: false, revision: nil, lastRevision: nil, messages: [], lastMessages: []))
    }

    func testWithoutARevisionTheArrayCompareIsKept() {
        let old = [ChatMessage(role: .user, content: "a", isStreaming: false)]
        var changed = old
        changed[0].content = "b"
        XCTAssertFalse(ChatTranscriptRenderDecision.shouldRender(hasRendered: true, revision: nil, lastRevision: nil, messages: old, lastMessages: old))
        XCTAssertTrue(ChatTranscriptRenderDecision.shouldRender(hasRendered: true, revision: nil, lastRevision: nil, messages: changed, lastMessages: old))
    }

    func testAnotherSessionsViewModelRendersEvenAtTheSameCount() {
        // The container is reused when SwiftUI shows a different session. The revision belongs to that session's
        // view model and is unique, so the switch is a revision change.
        let first = makeViewModel()
        let second = makeViewModel()
        first.addUserMessage(content: "x", images: [])
        second.addUserMessage(content: "x", images: [])
        XCTAssertTrue(ChatTranscriptRenderDecision.shouldRender(
            hasRendered: true,
            revision: second.chatRevision,
            lastRevision: first.chatRevision,
            messages: second.chatMessages,
            lastMessages: first.chatMessages
        ))
    }

    // MARK: stub

    private final class CacheStub: ACPSessionCacheDelegate {
        var cached: [ChatMessage]?
        func saveMessages(_ messages: [ChatMessage], for serverId: UUID, sessionId: String) {}
        func loadMessages(for serverId: UUID, sessionId: String) -> [ChatMessage]? { cached }
        func saveStopReason(_ reason: String, for serverId: UUID, sessionId: String) {}
        func loadStopReason(for serverId: UUID, sessionId: String) -> String? { nil }
        func clearCache(for serverId: UUID, sessionId: String) {}
        func clearCache(for serverId: UUID) {}
        func migrateCache(serverId: UUID, from placeholderId: String, to resolvedId: String) {}
        func hasCachedMessages(serverId: UUID, sessionId: String) -> Bool { cached != nil }
        func getLastMessagePreview(for serverId: UUID, sessionId: String) -> String? { nil }
        func loadChatFromStorage(sessionId: String, serverId: UUID) -> [ChatMessage] { [] }
        func persistChatToStorage(serverId: UUID, sessionId: String) {}
    }
}
