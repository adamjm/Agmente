import ACPClient
import Combine
import XCTest
@testable import ACPCode

/// Typing in the composer must not redraw the app shell, and the transcript scans and session-list reads must not
/// repeat without a change (text-performance work: the composer draft and the revision-keyed caches).
@MainActor
final class TypingRedrawTests: XCTestCase {

    // MARK: composer typing

    func testTypingDoesNotPublishOnSessionServerOrAppModels() {
        let suite = "TypingRedrawTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defaults.removePersistentDomain(forName: suite)
        let model = AppViewModel(storage: .inMemory(), defaults: defaults, shouldStartNetworkMonitoring: false, shouldConnectOnStartup: false)
        model.addServer(
            name: "Typing",
            scheme: "ws",
            host: "localhost:9998",
            token: "",
            cfAccessClientId: "",
            cfAccessClientSecret: "",
            workingDirectory: "/tmp"
        )
        let server = model.selectedServerViewModel!
        server.selectedSessionId = "typing-session"
        let session = server.currentSessionViewModel!

        var sessionChanges = 0
        var serverChanges = 0
        var appChanges = 0
        var draftChanges = 0
        let cancellables: [AnyCancellable] = [
            session.objectWillChange.sink { sessionChanges += 1 },
            server.objectWillChange.sink { serverChanges += 1 },
            model.objectWillChange.sink { appChanges += 1 },
            session.draft.objectWillChange.sink { draftChanges += 1 },
        ]

        for index in 1...10 {
            session.promptText = "keystroke \(index)"
        }

        XCTAssertEqual(session.promptText, "keystroke 10")
        XCTAssertEqual(draftChanges, 10, "the draft publishes once per keystroke")
        XCTAssertEqual(sessionChanges, 0, "typing must not publish on the session view model")
        XCTAssertEqual(serverChanges, 0, "typing must not publish on the server view model")
        XCTAssertEqual(appChanges, 0, "typing must not publish on the app model")
        withExtendedLifetime(cancellables) {}
    }

    // MARK: revision-keyed streaming scan

    func testHasStreamingMessageScansOnlyWhenTheTranscriptChanges() {
        let viewModel = ACPSessionViewModel(dependencies: ACPSessionViewModel.Dependencies(
            getService: { nil },
            append: { _ in },
            logWire: { _, _ in }
        ))

        viewModel.addUserMessage(content: "hello", images: [])
        let scansBeforeReads = viewModel.streamingScanCount
        for _ in 0..<10 {
            XCTAssertFalse(viewModel.hasStreamingMessage)
        }
        XCTAssertEqual(viewModel.streamingScanCount - scansBeforeReads, 1, "ten reads after one change scan once")

        viewModel.addAssistantMessage("reply")
        let scansAfterChange = viewModel.streamingScanCount
        for _ in 0..<10 {
            XCTAssertFalse(viewModel.hasStreamingMessage)
        }
        XCTAssertEqual(viewModel.streamingScanCount - scansAfterChange, 1, "a second change scans once more, then the reads are cached")
    }

    // MARK: session list storage

    func testFetchSessionsSeesSavedAndDeletedSessions() {
        let storage = SessionStorage.inMemory()
        let serverId = UUID()
        try! storage.saveServer(ACPServerConfiguration(
            id: serverId,
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            cfAccessClientId: "",
            cfAccessClientSecret: "",
            workingDirectory: "/tmp",
            serverType: .acp
        ))

        XCTAssertEqual(storage.fetchSessions(forServerId: serverId).count, 0)

        storage.saveSession(
            StoredSessionInfo(sessionId: "typing-s1", title: "one", cwd: "/tmp", updatedAt: Date()),
            forServerId: serverId
        )
        XCTAssertEqual(storage.fetchSessions(forServerId: serverId).map(\.sessionId), ["typing-s1"])

        storage.updateSession(sessionId: "typing-s1", forServerId: serverId, title: "renamed")
        XCTAssertEqual(storage.fetchSessions(forServerId: serverId).first?.title, "renamed")

        storage.deleteSession(sessionId: "typing-s1", forServerId: serverId)
        XCTAssertEqual(storage.fetchSessions(forServerId: serverId).count, 0)
    }
}
