import XCTest
import ACP
import ACPClient
@testable import ACPCode

@MainActor
final class ServerViewModelTests: XCTestCase {
    private final class TestCacheDelegate: ACPSessionCacheDelegate {
        var messages: [UUID: [String: [ChatMessage]]] = [:]
        var stopReasons: [UUID: [String: String]] = [:]

        func saveMessages(_ messages: [ChatMessage], for serverId: UUID, sessionId: String) {
            var serverMessages = self.messages[serverId] ?? [:]
            serverMessages[sessionId] = messages
            self.messages[serverId] = serverMessages
        }

        func loadMessages(for serverId: UUID, sessionId: String) -> [ChatMessage]? {
            messages[serverId]?[sessionId]
        }

        func saveStopReason(_ reason: String, for serverId: UUID, sessionId: String) {
            var serverReasons = stopReasons[serverId] ?? [:]
            serverReasons[sessionId] = reason
            stopReasons[serverId] = serverReasons
        }

        func loadStopReason(for serverId: UUID, sessionId: String) -> String? {
            stopReasons[serverId]?[sessionId]
        }

        func clearCache(for serverId: UUID, sessionId: String) {
            messages[serverId]?[sessionId] = nil
            stopReasons[serverId]?[sessionId] = nil
        }

        func clearCache(for serverId: UUID) {
            messages[serverId] = nil
            stopReasons[serverId] = nil
        }

        func migrateCache(serverId: UUID, from placeholderId: String, to resolvedId: String) {
            if let chat = messages[serverId]?[placeholderId], messages[serverId]?[resolvedId] == nil {
                messages[serverId, default: [:]][resolvedId] = chat
            }
            if let reason = stopReasons[serverId]?[placeholderId], stopReasons[serverId]?[resolvedId] == nil {
                stopReasons[serverId, default: [:]][resolvedId] = reason
            }
        }

        func hasCachedMessages(serverId: UUID, sessionId: String) -> Bool {
            messages[serverId]?[sessionId]?.isEmpty == false
        }

        func getLastMessagePreview(for serverId: UUID, sessionId: String) -> String? {
            messages[serverId]?[sessionId]?.last?.content
        }

        func loadChatFromStorage(sessionId: String, serverId: UUID) -> [ChatMessage] {
            []
        }

        func persistChatToStorage(serverId: UUID, sessionId: String) {}
    }

    private final class StorageBackedCacheDelegate: ACPSessionCacheDelegate {
        private let storage: SessionStorage
        var messages: [UUID: [String: [ChatMessage]]] = [:]
        var stopReasons: [UUID: [String: String]] = [:]

        init(storage: SessionStorage) {
            self.storage = storage
        }

        func saveMessages(_ messages: [ChatMessage], for serverId: UUID, sessionId: String) {
            var serverMessages = self.messages[serverId] ?? [:]
            serverMessages[sessionId] = messages
            self.messages[serverId] = serverMessages
        }

        func loadMessages(for serverId: UUID, sessionId: String) -> [ChatMessage]? {
            messages[serverId]?[sessionId]
        }

        func saveStopReason(_ reason: String, for serverId: UUID, sessionId: String) {
            var serverReasons = stopReasons[serverId] ?? [:]
            serverReasons[sessionId] = reason
            stopReasons[serverId] = serverReasons
        }

        func loadStopReason(for serverId: UUID, sessionId: String) -> String? {
            stopReasons[serverId]?[sessionId]
        }

        func clearCache(for serverId: UUID, sessionId: String) {
            messages[serverId]?[sessionId] = nil
            stopReasons[serverId]?[sessionId] = nil
        }

        func clearCache(for serverId: UUID) {
            messages[serverId] = nil
            stopReasons[serverId] = nil
        }

        func migrateCache(serverId: UUID, from placeholderId: String, to resolvedId: String) {
            if let chat = messages[serverId]?[placeholderId], messages[serverId]?[resolvedId] == nil {
                messages[serverId, default: [:]][resolvedId] = chat
            }
            if let reason = stopReasons[serverId]?[placeholderId], stopReasons[serverId]?[resolvedId] == nil {
                stopReasons[serverId, default: [:]][resolvedId] = reason
            }
        }

        func hasCachedMessages(serverId: UUID, sessionId: String) -> Bool {
            messages[serverId]?[sessionId]?.isEmpty == false
        }

        func getLastMessagePreview(for serverId: UUID, sessionId: String) -> String? {
            messages[serverId]?[sessionId]?.last?.content
        }

        func loadChatFromStorage(sessionId: String, serverId: UUID) -> [ChatMessage] {
            storage.fetchMessages(forSessionId: sessionId, serverId: serverId).map(ChatMessage.init(from:))
        }

        func persistChatToStorage(serverId: UUID, sessionId: String) {
            let storedMessages = (messages[serverId]?[sessionId] ?? []).filter { !$0.isStreaming }.map { $0.toStoredInfo() }
            guard !storedMessages.isEmpty else { return }
            storage.saveMessages(storedMessages, forSessionId: sessionId, serverId: serverId)
        }
    }

    // MARK: - Picked model and mode before the first prompt (goals plan 23.3, FR-89)

    private func pickedSessionNewResult(withConfigOption: Bool) -> ACP.Value {
        var object: [String: ACP.Value] = [
            "sessionId": .string("picked-session"),
            "cwd": .string("/tmp"),
            "modes": .object([
                "availableModes": .array([.object(["id": .string("ask"), "name": .string("Ask")])]),
                "currentModeId": .string("plan"),
            ]),
        ]
        if withConfigOption {
            object["configOptions"] = .array([
                .object([
                    "id": .string("model_choice"),
                    "name": .string("Model"),
                    "category": .string("model"),
                    "type": .string("select"),
                    "currentValue": .string("gpt"),
                    "options": .array([
                        .object(["value": .string("gpt"), "name": .string("GPT")]),
                        .object(["value": .string("claude"), "name": .string("Claude")]),
                    ]),
                ]),
            ])
        } else {
            object["models"] = .object([
                "availableModels": .array([
                    .object(["modelId": .string("fast"), "name": .string("Fast")]),
                    .object(["modelId": .string("deep"), "name": .string("Deep")]),
                ]),
                "currentModelId": .string("fast"),
            ])
        }
        return .object(object)
    }

    /// Answers session/new with the offer above, and each set call. `refuse` answers a method with an error,
    /// `silent` leaves it unanswered.
    private func answerPickedSessionMethods(
        connection: RecordingWebSocketConnection,
        withConfigOption: Bool = false,
        refuse: Set<String> = [],
        silent: Set<String> = []
    ) {
        let newResult = pickedSessionNewResult(withConfigOption: withConfigOption)
        Task {
            var answered = Set<String>()
            for _ in 0..<400 {
                for request in self.sentRequests(connection: connection) {
                    guard let method = request["method"] as? String,
                          let id = request["id"] as? Int,
                          !answered.contains(method),
                          !silent.contains(method) else { continue }
                    if method == "session/new" {
                        if refuse.contains(method) {
                            try? self.enqueueError(id: id, error: .serverError(code: -32603, message: "refused"), on: connection)
                        } else {
                            try? self.enqueueResponse(id: id, result: newResult, on: connection)
                        }
                    } else if method.hasPrefix("session/set_") {
                        if refuse.contains(method) {
                            try? self.enqueueError(id: id, error: .serverError(code: -32602, message: "refused"), on: connection)
                        } else {
                            try? self.enqueueResponse(id: id, result: .object([:]), on: connection)
                        }
                    } else if method == "_acpcode/projects/list" {
                        // A gateway session asks for the project's default mode before session/new.
                        try? self.enqueueResponse(id: id, result: .object(["projects": .array([])]), on: connection)
                    } else {
                        continue
                    }
                    answered.insert(method)
                }
                try? await Task.sleep(nanoseconds: 10_000_000)
            }
        }
    }

    private func pickedOrder(_ connection: RecordingWebSocketConnection) -> [String] {
        let watched: Set<String> = [
            "session/new", "session/set_model", "session/set_mode", "session/set_config_option", "session/prompt",
        ]
        return sentRequests(connection: connection).compactMap { $0["method"] as? String }.filter { watched.contains($0) }
    }

    /// Starts a new session with the picks, then sends a first prompt. Returns the view model.
    private func startPickedSessionAndSendFirstPrompt(
        controls: RunnerControlChoice,
        connection: RecordingWebSocketConnection,
        controlDeadline: TimeInterval = 10,
        firstDraft: String? = nil,
        firstMessage: String? = nil,
        initialize: Bool = true,
        workingDirectory: String? = nil,
        configure: (ServerViewModel) -> Void = { _ in }
    ) async throws -> ServerViewModel {
        let provider = RecordingWebSocketProvider(connection: connection)
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil),
            socketProvider: provider
        )
        let service = ACPService(client: client)
        try await service.connect()

        let suiteName = "PickedControls.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        manager.setServiceForTesting(service)
        Task {
            guard let initRequest = await self.waitForSentRequest(connection: connection, method: "initialize"),
                  let initId = initRequest["id"] as? Int else { return }
            try? self.enqueueResponse(id: initId, result: .object(["status": .string("ok")]), on: connection)
        }
        if initialize {
            let initialized = await manager.initializeAndWait(
                payload: ACPInitializationPayload(clientName: "ACP Code iOS", clientVersion: "0.1.0")
            )
            XCTAssertTrue(initialized)
        }

        let serverViewModel = ServerViewModel(
            id: UUID(),
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: "/tmp",
            connectionManager: manager,
            getService: { manager.service },
            append: { _ in },
            logWire: { _, _ in },
            cacheDelegate: TestCacheDelegate(),
            storage: SessionStorage.inMemory()
        )
        serverViewModel.controlDeadlineSeconds = controlDeadline
        serverViewModel.pendingFirstDraft = firstDraft.map { PendingBuilderMessage(text: $0, slug: "mail", serverId: serverViewModel.id) }
        configure(serverViewModel)
        // With a first message the new-session path sends it itself; else the test sends one like the composer does.
        serverViewModel.startNewSession(workingDirectory: workingDirectory, mcpEnabledIDs: nil, controls: controls, firstMessage: firstMessage)
        if firstMessage == nil { serverViewModel.sendPrompt(promptText: "hello", images: []) }
        return serverViewModel
    }

    func testPickedModelAndModeAreSetBeforeTheFirstPrompt() async throws {
        let connection = RecordingWebSocketConnection()
        answerPickedSessionMethods(connection: connection)
        let viewModel = try await startPickedSessionAndSendFirstPrompt(
            controls: RunnerControlChoice(model: "deep", mode: "ask", runnerId: "picked-runner"),
            connection: connection
        )
        _ = await waitForSentRequest(connection: connection, method: "session/prompt")
        XCTAssertEqual(pickedOrder(connection), ["session/new", "session/set_model", "session/set_mode", "session/prompt"])
        // The view model must outlive the test: its tasks stop when it is freed.
        withExtendedLifetime(viewModel) {}
    }

    /// The builder's first message must be in the composer of the session the person ends up in.
    func testTheFirstDraftSurvivesTheChangeToTheRealSessionId() async throws {
        let connection = RecordingWebSocketConnection()
        answerPickedSessionMethods(connection: connection)
        let viewModel = try await startPickedSessionAndSendFirstPrompt(
            controls: RunnerControlChoice(model: nil, mode: nil, runnerId: "picked-runner"),
            connection: connection,
            firstDraft: "Sort my mail"
        )
        _ = await waitForSentRequest(connection: connection, method: "session/prompt")
        XCTAssertEqual(viewModel.currentSessionViewModel?.draft.text, "Sort my mail")
        XCTAssertNil(viewModel.pendingFirstDraft)
    }

    // MARK: The first message typed in the new-session sheet (simplify 5)

    private var noControls: RunnerControlChoice { RunnerControlChoice(model: nil, mode: nil, runnerId: "picked-runner") }

    private func promptTexts(_ connection: RecordingWebSocketConnection) -> [String] {
        sentRequests(connection: connection)
            .filter { $0["method"] as? String == "session/prompt" }
            .compactMap { ($0["params"] as? [String: Any])?["prompt"] as? [[String: Any]] }
            .map { $0.compactMap { $0["text"] as? String }.joined() }
    }

    func testTheFirstMessageIsSentOnceInTheNewSession() async throws {
        let connection = RecordingWebSocketConnection()
        answerPickedSessionMethods(connection: connection)
        let viewModel = try await startPickedSessionAndSendFirstPrompt(
            controls: noControls, connection: connection, firstMessage: "Plan the week"
        )
        _ = await waitForSentRequest(connection: connection, method: "session/prompt")
        try? await Task.sleep(nanoseconds: 100_000_000)
        XCTAssertEqual(promptTexts(connection), ["Plan the week"])
        XCTAssertEqual(viewModel.sessionId, "picked-session")
        XCTAssertEqual(viewModel.currentSessionViewModel?.chatMessages.first?.content, "Plan the week")
        XCTAssertEqual(viewModel.currentSessionViewModel?.draft.text, "", "it was sent, so it is not left in the box too")
        XCTAssertNil(viewModel.unsentFirstMessage)
    }

    func testAFirstMessageThatCannotBeSentYetWaitsInTheMessageBox() async throws {
        let connection = RecordingWebSocketConnection()
        let viewModel = try await startPickedSessionAndSendFirstPrompt(
            controls: noControls, connection: connection, firstMessage: "Plan the week", initialize: false
        )
        try? await Task.sleep(nanoseconds: 100_000_000)
        XCTAssertEqual(viewModel.currentSessionViewModel?.draft.text, "Plan the week")
        XCTAssertFalse(hasSentRequest(connection: connection, method: "session/prompt"))
    }

    func testAFirstMessageIsKeptWhenTheSessionCannotBeCreated() async throws {
        let connection = RecordingWebSocketConnection()
        answerPickedSessionMethods(connection: connection, refuse: ["session/new"])
        let viewModel = try await startPickedSessionAndSendFirstPrompt(
            controls: noControls, connection: connection, firstMessage: "Plan the week"
        )
        for _ in 0..<200 where viewModel.sessionCreateError == nil { try? await Task.sleep(nanoseconds: 10_000_000) }
        XCTAssertEqual(viewModel.unsentFirstMessage, "Plan the week")
        XCTAssertFalse(hasSentRequest(connection: connection, method: "session/prompt"))
        viewModel.dismissSessionCreateError()
        XCTAssertNil(viewModel.unsentFirstMessage)
    }

    /// The header mark and the session menu read the gateway's list, so a new session must be in it at once.
    func testANewGatewaySessionReloadsTheHomeList() async throws {
        let connection = RecordingWebSocketConnection()
        answerPickedSessionMethods(connection: connection)
        var reloads = 0
        let viewModel = try await startPickedSessionAndSendFirstPrompt(
            controls: noControls, connection: connection, firstMessage: "hi",
            // A gateway session is started in a project's folder, never without one.
            workingDirectory: "/tmp",
            configure: { server in
                server.updateGatewayInfo(GatewayInfo(version: "0.3.0-dev", extensions: ["sessions"]))
                server.onGatewayHomeRefresh = { reloads += 1 }
            }
        )
        _ = await waitForSentRequest(connection: connection, method: "session/prompt")
        XCTAssertEqual(reloads, 1)
        withExtendedLifetime(viewModel) {}
    }

    /// The picks show in the session's own menus, or the person would see the default and think nothing was set.
    func testThePickedModeAndModelShowInTheSession() async throws {
        let connection = RecordingWebSocketConnection()
        answerPickedSessionMethods(connection: connection)
        let viewModel = try await startPickedSessionAndSendFirstPrompt(
            controls: RunnerControlChoice(model: "deep", mode: "ask", runnerId: "picked-runner"),
            connection: connection
        )
        _ = await waitForSentRequest(connection: connection, method: "session/prompt")
        XCTAssertEqual(viewModel.currentSessionViewModel?.currentModeId, "ask")
        XCTAssertEqual(viewModel.currentSessionViewModel?.currentModelId, "deep")
    }

    func testARefusedSetDoesNotStopThePrompt() async throws {
        let connection = RecordingWebSocketConnection()
        answerPickedSessionMethods(connection: connection, refuse: ["session/set_model"])
        let viewModel = try await startPickedSessionAndSendFirstPrompt(
            controls: RunnerControlChoice(model: "deep", mode: "ask", runnerId: "picked-runner"),
            connection: connection
        )
        _ = await waitForSentRequest(connection: connection, method: "session/prompt")
        XCTAssertEqual(pickedOrder(connection), ["session/new", "session/set_model", "session/set_mode", "session/prompt"])
        // The view model must outlive the test: its tasks stop when it is freed.
        withExtendedLifetime(viewModel) {}
    }

    func testAnUnansweredSetReleasesThePromptAtTheDeadline() async throws {
        let connection = RecordingWebSocketConnection()
        answerPickedSessionMethods(connection: connection, silent: ["session/set_model"])
        let viewModel = try await startPickedSessionAndSendFirstPrompt(
            controls: RunnerControlChoice(model: "deep", mode: nil, runnerId: "picked-runner"),
            connection: connection,
            controlDeadline: 0.3
        )
        _ = await waitForSentRequest(connection: connection, method: "session/prompt")
        XCTAssertEqual(pickedOrder(connection), ["session/new", "session/set_model", "session/prompt"],
                       "the prompt goes on at the deadline, after the set was sent")
        // The view model must outlive the test: its tasks stop when it is freed.
        withExtendedLifetime(viewModel) {}
    }

    func testAModelConfigOptionIsSetWithSetConfigOptionBeforeThePrompt() async throws {
        let connection = RecordingWebSocketConnection()
        answerPickedSessionMethods(connection: connection, withConfigOption: true)
        let viewModel = try await startPickedSessionAndSendFirstPrompt(
            controls: RunnerControlChoice(model: "claude", mode: "ask", runnerId: "picked-runner"),
            connection: connection
        )
        _ = await waitForSentRequest(connection: connection, method: "session/prompt")
        XCTAssertEqual(pickedOrder(connection), ["session/new", "session/set_config_option", "session/set_mode", "session/prompt"],
                       "the config option wins over the models object (D-112)")
        let setConfig = try XCTUnwrap(sentRequests(connection: connection).first { $0["method"] as? String == "session/set_config_option" })
        let params = try XCTUnwrap(setConfig["params"] as? [String: Any])
        XCTAssertEqual(params["configId"] as? String, "model_choice")
        XCTAssertEqual(params["value"] as? String, "claude")
        // The view model must outlive the test: its tasks stop when it is freed.
        withExtendedLifetime(viewModel) {}
    }

    private final class RecordingWebSocketConnection: WebSocketConnection, @unchecked Sendable {
        private let lock = NSLock()
        private var events: [WebSocketEvent] = []
        private(set) var sentTexts: [String] = []

        func connect(headers: [String : String]) async throws {}

        func send(text: String) async throws {
            lock.lock()
            sentTexts.append(text)
            lock.unlock()
        }

        func receive() async throws -> WebSocketEvent {
            while true {
                lock.lock()
                if !events.isEmpty {
                    let event = events.removeFirst()
                    lock.unlock()
                    return event
                }
                lock.unlock()
                try await Task.sleep(nanoseconds: 1_000_000)
            }
        }

        func close() async {}
        func ping() async throws {}

        func enqueue(_ event: WebSocketEvent) {
            lock.lock()
            events.append(event)
            lock.unlock()
        }

        func sentTextsSnapshot() -> [String] {
            lock.lock()
            defer { lock.unlock() }
            return sentTexts
        }
    }

    private struct RecordingWebSocketProvider: WebSocketProviding, @unchecked Sendable {
        let connection: RecordingWebSocketConnection

        func makeConnection(url: URL) -> WebSocketConnection {
            connection
        }
    }

    private func extractRequest(from text: String) throws -> [String: Any] {
        let data = try XCTUnwrap(text.data(using: .utf8))
        return try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
    }

    private func sentRequests(connection: RecordingWebSocketConnection) -> [[String: Any]] {
        connection.sentTextsSnapshot().compactMap { text in
            try? extractRequest(from: text)
        }
    }

    private func hasSentRequest(connection: RecordingWebSocketConnection, method: String) -> Bool {
        sentRequests(connection: connection).contains { request in
            request["method"] as? String == method
        }
    }

    private func waitForSentRequest(
        connection: RecordingWebSocketConnection,
        method: String,
        attempts: Int = 200
    ) async -> [String: Any]? {
        for _ in 0..<attempts {
            if let request = sentRequests(connection: connection).first(where: { $0["method"] as? String == method }) {
                return request
            }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        return nil
    }

    private func enqueueResponse(id: Int, result: ACP.Value, on connection: RecordingWebSocketConnection) throws {
        let response = ACPWireMessage.response(.init(id: .int(id), result: result))
        let data = try JSONEncoder().encode(response)
        let text = String(decoding: data, as: UTF8.self)
        connection.enqueue(.text(text))
    }

    private func enqueueError(id: Int, error: ACPError, on connection: RecordingWebSocketConnection) throws {
        let response = ACPWireMessage.response(.init(id: .int(id), error: error))
        let data = try JSONEncoder().encode(response)
        let text = String(decoding: data, as: UTF8.self)
        connection.enqueue(.text(text))
    }

    private func makeStoredServer(id: UUID, workingDirectory: String = "/tmp") -> ACPServerConfiguration {
        ACPServerConfiguration(
            id: id,
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            cfAccessClientId: "",
            cfAccessClientSecret: "",
            workingDirectory: workingDirectory,
            serverType: .acp
        )
    }

    func testPendingWorkingDirectoryUpdateFlowsIntoSessionCreationAndPrompt() async throws {
        let connection = RecordingWebSocketConnection()
        let provider = RecordingWebSocketProvider(connection: connection)
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil),
            socketProvider: provider
        )
        let service = ACPService(client: client)
        try await service.connect()

        let suiteName = "ServerViewModelTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        manager.setServiceForTesting(service)

        Task {
            guard let initRequest = await self.waitForSentRequest(connection: connection, method: "initialize"),
                  let initId = initRequest["id"] as? Int else {
                return
            }
            try? self.enqueueResponse(id: initId, result: .object(["status": .string("ok")]), on: connection)
        }

        let initialized = await manager.initializeAndWait(
            payload: ACPInitializationPayload(clientName: "ACP Code iOS", clientVersion: "0.1.0")
        )
        XCTAssertTrue(initialized)

        let storage = SessionStorage.inMemory()
        let cacheDelegate = TestCacheDelegate()
        let serverId = UUID()
        let serverViewModel = ServerViewModel(
            id: serverId,
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: "/default",
            connectionManager: manager,
            getService: { manager.service },
            append: { _ in },
            logWire: { _, _ in },
            cacheDelegate: cacheDelegate,
            storage: storage
        )

        serverViewModel.sendNewSession()
        let placeholderId = try XCTUnwrap(serverViewModel.selectedSessionId)
        XCTAssertTrue(serverViewModel.isPendingSession)

        serverViewModel.updatePendingSessionWorkingDirectory("/tmp/custom-project")

        Task {
            guard let newSessionRequest = await self.waitForSentRequest(connection: connection, method: "session/new"),
                  let newSessionId = newSessionRequest["id"] as? Int else {
                return
            }
            try? self.enqueueResponse(
                id: newSessionId,
                result: .object([
                    "sessionId": .string("server-session-123"),
                    "cwd": .string("/tmp/custom-project")
                ]),
                on: connection
            )

            guard let promptRequest = await self.waitForSentRequest(connection: connection, method: "session/prompt"),
                  let promptId = promptRequest["id"] as? Int else {
                return
            }
            try? self.enqueueResponse(
                id: promptId,
                result: .object(["stopReason": .string("end_turn")]),
                on: connection
            )
        }

        serverViewModel.sendPrompt(promptText: "hello", images: [])

        let newSessionRequestMaybe = await waitForSentRequest(connection: connection, method: "session/new")
        let newSessionRequest = try XCTUnwrap(newSessionRequestMaybe)
        let newSessionParams = try XCTUnwrap(newSessionRequest["params"] as? [String: Any])
        XCTAssertEqual(newSessionParams["cwd"] as? String, "/tmp/custom-project")

        let promptRequestMaybe = await waitForSentRequest(connection: connection, method: "session/prompt")
        let promptRequest = try XCTUnwrap(promptRequestMaybe)
        let promptParams = try XCTUnwrap(promptRequest["params"] as? [String: Any])
        XCTAssertEqual(promptParams["sessionId"] as? String, "server-session-123")
        XCTAssertNotEqual(promptParams["sessionId"] as? String, placeholderId)
        XCTAssertFalse(hasSentRequest(connection: connection, method: "session/load"))

        let currentMessages = try XCTUnwrap(serverViewModel.currentSessionViewModel?.chatMessages)
        XCTAssertEqual(currentMessages.first?.content, "hello")
        XCTAssertEqual(cacheDelegate.messages[serverId]?["server-session-123"]?.first?.content, "hello")
        XCTAssertNil(cacheDelegate.messages[serverId]?[placeholderId])
    }

    func testFreshlyCreatedEmptySessionDoesNotTriggerSessionLoad() async throws {
        let connection = RecordingWebSocketConnection()
        let provider = RecordingWebSocketProvider(connection: connection)
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil),
            socketProvider: provider
        )
        let service = ACPService(client: client)
        try await service.connect()

        let suiteName = "ServerViewModelTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        manager.setServiceForTesting(service)

        Task {
            guard let initRequest = await self.waitForSentRequest(connection: connection, method: "initialize"),
                  let initId = initRequest["id"] as? Int else {
                return
            }
            try? self.enqueueResponse(id: initId, result: .object(["status": .string("ok")]), on: connection)
        }

        let initialized = await manager.initializeAndWait(
            payload: ACPInitializationPayload(clientName: "ACP Code iOS", clientVersion: "0.1.0")
        )
        XCTAssertTrue(initialized)

        let serverViewModel = ServerViewModel(
            id: UUID(),
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: "/tmp",
            connectionManager: manager,
            getService: { manager.service },
            append: { _ in },
            logWire: { _, _ in },
            cacheDelegate: TestCacheDelegate(),
            storage: SessionStorage.inMemory()
        )

        Task {
            guard let newSessionRequest = await self.waitForSentRequest(connection: connection, method: "session/new"),
                  let newSessionId = newSessionRequest["id"] as? Int else {
                return
            }
            try? self.enqueueResponse(
                id: newSessionId,
                result: .object([
                    "sessionId": .string("server-session-empty"),
                    "cwd": .string("/tmp")
                ]),
                on: connection
            )
        }

        serverViewModel.sendNewSession()

        let newSessionRequestMaybe = await waitForSentRequest(connection: connection, method: "session/new")
        _ = try XCTUnwrap(newSessionRequestMaybe)

        try await Task.sleep(nanoseconds: 100_000_000)

        XCTAssertEqual(serverViewModel.sessionId, "server-session-empty")
        XCTAssertEqual(serverViewModel.lastLoadedSession, "server-session-empty")
        XCTAssertTrue(manager.isSessionMaterialized("server-session-empty"))
        XCTAssertFalse(hasSentRequest(connection: connection, method: "session/load"))

        serverViewModel.openSession("server-session-empty")

        try await Task.sleep(nanoseconds: 100_000_000)

        XCTAssertFalse(hasSentRequest(connection: connection, method: "session/load"))
    }

    func testFailedSessionCreationDoesNotSendPromptForPlaceholderSession() async throws {
        let connection = RecordingWebSocketConnection()
        let provider = RecordingWebSocketProvider(connection: connection)
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil),
            socketProvider: provider
        )
        let service = ACPService(client: client)
        try await service.connect()

        let suiteName = "ServerViewModelTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        manager.setServiceForTesting(service)

        Task {
            guard let initRequest = await self.waitForSentRequest(connection: connection, method: "initialize"),
                  let initId = initRequest["id"] as? Int else {
                return
            }
            try? self.enqueueResponse(id: initId, result: .object(["status": .string("ok")]), on: connection)
        }

        let initialized = await manager.initializeAndWait(
            payload: ACPInitializationPayload(clientName: "ACP Code iOS", clientVersion: "0.1.0")
        )
        XCTAssertTrue(initialized)

        let serverViewModel = ServerViewModel(
            id: UUID(),
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: "/Users/penlv/Code/Agmente-oss",
            connectionManager: manager,
            getService: { manager.service },
            append: { _ in },
            logWire: { _, _ in },
            cacheDelegate: TestCacheDelegate(),
            storage: SessionStorage.inMemory()
        )

        serverViewModel.sendNewSession()

        Task {
            guard let newSessionRequest = await self.waitForSentRequest(connection: connection, method: "session/new"),
                  let newSessionId = newSessionRequest["id"] as? Int else {
                return
            }
            try? self.enqueueError(
                id: newSessionId,
                error: .serverError(code: -32603, message: "Directory does not exist or cannot be accessed"),
                on: connection
            )
        }

        serverViewModel.sendPrompt(promptText: "hello", images: [])

        let newSessionRequestMaybe = await waitForSentRequest(connection: connection, method: "session/new")
        _ = try XCTUnwrap(newSessionRequestMaybe)

        try await Task.sleep(nanoseconds: 100_000_000)

        XCTAssertEqual(serverViewModel.sessionId, "")
        XCTAssertNil(serverViewModel.selectedSessionId)
        XCTAssertFalse(hasSentRequest(connection: connection, method: "session/prompt"))
    }

    func testResolvedSessionReplacesPlaceholderInStorageAndPersistsTranscript() async throws {
        let connection = RecordingWebSocketConnection()
        let provider = RecordingWebSocketProvider(connection: connection)
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil),
            socketProvider: provider
        )
        let service = ACPService(client: client)
        try await service.connect()

        let suiteName = "ServerViewModelTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        manager.setServiceForTesting(service)

        Task {
            guard let initRequest = await self.waitForSentRequest(connection: connection, method: "initialize"),
                  let initId = initRequest["id"] as? Int else {
                return
            }
            try? self.enqueueResponse(id: initId, result: .object(["status": .string("ok")]), on: connection)
        }

        let didInitialize = await manager.initializeAndWait(
            payload: ACPInitializationPayload(clientName: "ACP Code iOS", clientVersion: "0.1.0")
        )
        XCTAssertTrue(didInitialize)

        let serverId = UUID()
        let storage = SessionStorage.inMemory()
        try! storage.saveServer(makeStoredServer(id: serverId))
        let cacheDelegate = StorageBackedCacheDelegate(storage: storage)
        let serverViewModel = ServerViewModel(
            id: serverId,
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: "/tmp",
            connectionManager: manager,
            getService: { manager.service },
            append: { _ in },
            logWire: { _, _ in },
            cacheDelegate: cacheDelegate,
            storage: storage
        )

        Task {
            guard let newSessionRequest = await self.waitForSentRequest(connection: connection, method: "session/new"),
                  let newSessionId = newSessionRequest["id"] as? Int else {
                return
            }
            try? self.enqueueResponse(
                id: newSessionId,
                result: .object([
                    "sessionId": .string("copilot-session-1"),
                    "cwd": .string("/tmp")
                ]),
                on: connection
            )

            guard let promptRequest = await self.waitForSentRequest(connection: connection, method: "session/prompt"),
                  let promptId = promptRequest["id"] as? Int else {
                return
            }
            try? self.enqueueResponse(
                id: promptId,
                result: .object(["stopReason": .string("end_turn")]),
                on: connection
            )
        }

        serverViewModel.sendNewSession()
        let placeholderId = try XCTUnwrap(serverViewModel.selectedSessionId)

        serverViewModel.sendPrompt(promptText: "hello from copilot", images: [])
        try await Task.sleep(nanoseconds: 200_000_000)

        let storedSessions = storage.fetchSessions(forServerId: serverId)
        XCTAssertEqual(storedSessions.map(\.sessionId), ["copilot-session-1"])
        XCTAssertFalse(storedSessions.contains(where: { $0.sessionId == placeholderId }))

        let storedMessages = storage.fetchMessages(forSessionId: "copilot-session-1", serverId: serverId)
        XCTAssertEqual(storedMessages.first?.content, "hello from copilot")
        XCTAssertTrue(storage.fetchMessages(forSessionId: placeholderId, serverId: serverId).isEmpty)
    }

    func testCachedSessionsReopenFromStorageForLoadCapableAgents() async throws {
        let serverId = UUID()
        let storage = SessionStorage.inMemory()
        try! storage.saveServer(makeStoredServer(id: serverId))
        storage.saveSession(
            StoredSessionInfo(
                sessionId: "copilot-session-1",
                title: "hello from copilot",
                cwd: "/tmp",
                updatedAt: Date()
            ),
            forServerId: serverId
        )
        let restoredSnapshot = [ChatMessage(role: .user, content: "hello from copilot", isStreaming: false)]
        storage.saveMessages(
            restoredSnapshot.map { $0.toStoredInfo() },
            forSessionId: "copilot-session-1",
            serverId: serverId
        )

        let suiteName = "ServerViewModelTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        let cacheDelegate = StorageBackedCacheDelegate(storage: storage)

        let serverViewModel = ServerViewModel(
            id: serverId,
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: "/tmp",
            connectionManager: manager,
            getService: { nil },
            append: { _ in },
            logWire: { _, _ in },
            cacheDelegate: cacheDelegate,
            storage: storage
        )

        serverViewModel.fetchSessionList()

        XCTAssertEqual(serverViewModel.sessionSummaries.map(\.id), ["copilot-session-1"])

        serverViewModel.openSession("copilot-session-1")

        let restoredMessages = try XCTUnwrap(serverViewModel.currentSessionViewModel?.chatMessages)
        XCTAssertEqual(restoredMessages.first?.content, "hello from copilot")
    }

    // MARK: - Session Re-materialization Tests

    func testOpenStoredSessionSendsSessionLoadWhenAgentSupportsIt() async throws {
        // Simulates: app restart with a persisted session, agent supports session/load.
        // The session is in Core Data but NOT materialized on the server.
        // openSession should call session/load to re-materialize.
        let connection = RecordingWebSocketConnection()
        let provider = RecordingWebSocketProvider(connection: connection)
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil),
            socketProvider: provider
        )
        let service = ACPService(client: client)
        try await service.connect()

        let suiteName = "ServerViewModelTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        manager.setServiceForTesting(service)

        // Initialize with loadSession: true
        Task {
            guard let initRequest = await self.waitForSentRequest(connection: connection, method: "initialize"),
                  let initId = initRequest["id"] as? Int else { return }
            try? self.enqueueResponse(id: initId, result: .object([
                "protocolVersion": .number(1),
                "agentCapabilities": .object([
                    "loadSession": .bool(true)
                ])
            ]), on: connection)
        }

        let initialized = await manager.initializeAndWait(
            payload: ACPInitializationPayload(clientName: "ACP Code iOS", clientVersion: "0.1.0")
        )
        XCTAssertTrue(initialized)

        let serverId = UUID()
        let storage = SessionStorage.inMemory()
        try! storage.saveServer(makeStoredServer(id: serverId))
        storage.saveSession(
            StoredSessionInfo(sessionId: "stale-session-1", title: "old chat", cwd: "/tmp", updatedAt: Date()),
            forServerId: serverId
        )
        storage.saveMessages(
            [ChatMessage(role: .user, content: "old message", isStreaming: false).toStoredInfo()],
            forSessionId: "stale-session-1",
            serverId: serverId
        )

        let cacheDelegate = StorageBackedCacheDelegate(storage: storage)
        let serverViewModel = ServerViewModel(
            id: serverId,
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: "/tmp",
            connectionManager: manager,
            getService: { manager.service },
            append: { _ in },
            logWire: { _, _ in },
            cacheDelegate: cacheDelegate,
            storage: storage
        )

        // Set agentInfo so canLoadSession() reads the real capability
        serverViewModel.updateAgentInfo(AgentProfile(
            id: nil, name: "test-agent", title: "Test", version: "1.0",
            description: nil, modes: [],
            capabilities: AgentCapabilityState(loadSession: true),
            verifications: []
        ))

        serverViewModel.fetchSessionList()
        XCTAssertFalse(manager.isSessionMaterialized("stale-session-1"))

        // Enqueue response for session/load
        Task {
            guard let loadRequest = await self.waitForSentRequest(connection: connection, method: "session/load"),
                  let loadId = loadRequest["id"] as? Int else { return }
            try? self.enqueueResponse(id: loadId, result: .object([:]), on: connection)
        }

        serverViewModel.openSession("stale-session-1")

        // Verify session/load was sent with the correct session ID
        let loadRequest = await waitForSentRequest(connection: connection, method: "session/load")
        XCTAssertNotNil(loadRequest, "session/load should be sent for a stored but non-materialized session")
        if let params = loadRequest?["params"] as? [String: Any] {
            XCTAssertEqual(params["sessionId"] as? String, "stale-session-1")
        }
    }

    func testOpenStoredSessionSkipsLoadWhenAgentDoesNotSupportIt() async throws {
        // Agent without session/load capability — should NOT call session/load,
        // just show cached messages.
        let connection = RecordingWebSocketConnection()
        let provider = RecordingWebSocketProvider(connection: connection)
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil),
            socketProvider: provider
        )
        let service = ACPService(client: client)
        try await service.connect()

        let suiteName = "ServerViewModelTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        manager.setServiceForTesting(service)

        Task {
            guard let initRequest = await self.waitForSentRequest(connection: connection, method: "initialize"),
                  let initId = initRequest["id"] as? Int else { return }
            try? self.enqueueResponse(id: initId, result: .object([
                "protocolVersion": .number(1),
                "agentCapabilities": .object([
                    "loadSession": .bool(false)
                ])
            ]), on: connection)
        }

        let initialized = await manager.initializeAndWait(
            payload: ACPInitializationPayload(clientName: "ACP Code iOS", clientVersion: "0.1.0")
        )
        XCTAssertTrue(initialized)

        let serverId = UUID()
        let storage = SessionStorage.inMemory()
        try! storage.saveServer(makeStoredServer(id: serverId))
        storage.saveSession(
            StoredSessionInfo(sessionId: "stale-session-2", title: "old chat", cwd: "/tmp", updatedAt: Date()),
            forServerId: serverId
        )
        storage.saveMessages(
            [ChatMessage(role: .user, content: "cached msg", isStreaming: false).toStoredInfo()],
            forSessionId: "stale-session-2",
            serverId: serverId
        )

        let cacheDelegate = StorageBackedCacheDelegate(storage: storage)
        let serverViewModel = ServerViewModel(
            id: serverId,
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: "/tmp",
            connectionManager: manager,
            getService: { manager.service },
            append: { _ in },
            logWire: { _, _ in },
            cacheDelegate: cacheDelegate,
            storage: storage
        )

        serverViewModel.updateAgentInfo(AgentProfile(
            id: nil, name: "test-agent", title: "Test", version: "1.0",
            description: nil, modes: [],
            capabilities: AgentCapabilityState(loadSession: false),
            verifications: []
        ))

        serverViewModel.fetchSessionList()
        serverViewModel.openSession("stale-session-2")

        try await Task.sleep(nanoseconds: 100_000_000)

        XCTAssertFalse(hasSentRequest(connection: connection, method: "session/load"),
                       "session/load must NOT be sent when agent doesn't support it")

        let messages = try XCTUnwrap(serverViewModel.currentSessionViewModel?.chatMessages)
        XCTAssertFalse(messages.isEmpty, "Cached messages should still be shown")
    }

    func testSendPromptPreflightCallsSessionLoadForNonMaterializedSession() async throws {
        // Simulates: session is active but not materialized (e.g., openSession
        // didn't fire load, or connection was lost and restored). sendPrompt
        // should call session/load before session/prompt.
        let connection = RecordingWebSocketConnection()
        let provider = RecordingWebSocketProvider(connection: connection)
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil),
            socketProvider: provider
        )
        let service = ACPService(client: client)
        try await service.connect()

        let suiteName = "ServerViewModelTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        manager.setServiceForTesting(service)

        Task {
            guard let initRequest = await self.waitForSentRequest(connection: connection, method: "initialize"),
                  let initId = initRequest["id"] as? Int else { return }
            try? self.enqueueResponse(id: initId, result: .object([
                "protocolVersion": .number(1),
                "agentCapabilities": .object([
                    "loadSession": .bool(true)
                ])
            ]), on: connection)
        }

        let initialized = await manager.initializeAndWait(
            payload: ACPInitializationPayload(clientName: "ACP Code iOS", clientVersion: "0.1.0")
        )
        XCTAssertTrue(initialized)

        let serverId = UUID()
        let storage = SessionStorage.inMemory()
        try! storage.saveServer(makeStoredServer(id: serverId))

        let serverViewModel = ServerViewModel(
            id: serverId,
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: "/tmp",
            connectionManager: manager,
            getService: { manager.service },
            append: { _ in },
            logWire: { _, _ in },
            cacheDelegate: TestCacheDelegate(),
            storage: storage
        )

        serverViewModel.updateAgentInfo(AgentProfile(
            id: nil, name: "test-agent", title: "Test", version: "1.0",
            description: nil, modes: [],
            capabilities: AgentCapabilityState(loadSession: true),
            verifications: []
        ))

        // Manually set active session without materializing it — simulates
        // a session that was set up without going through the normal create flow.
        serverViewModel.setActiveSession("orphaned-session-1")
        XCTAssertFalse(manager.isSessionMaterialized("orphaned-session-1"))

        // Enqueue responses for session/load then session/prompt
        Task {
            guard let loadRequest = await self.waitForSentRequest(connection: connection, method: "session/load"),
                  let loadId = loadRequest["id"] as? Int else { return }
            try? self.enqueueResponse(id: loadId, result: .object([:]), on: connection)

            guard let promptRequest = await self.waitForSentRequest(connection: connection, method: "session/prompt"),
                  let promptId = promptRequest["id"] as? Int else { return }
            try? self.enqueueResponse(
                id: promptId,
                result: .object(["stopReason": .string("end_turn")]),
                on: connection
            )
        }

        serverViewModel.sendPrompt(promptText: "hello after restart", images: [])

        // Wait for both requests
        let loadReq = await waitForSentRequest(connection: connection, method: "session/load")
        let promptReq = await waitForSentRequest(connection: connection, method: "session/prompt")
        XCTAssertNotNil(loadReq, "session/load preflight should fire for non-materialized session")
        XCTAssertNotNil(promptReq, "session/prompt should follow session/load")

        // Verify ordering: session/load comes before session/prompt
        let allRequests = sentRequests(connection: connection)
        let methods = allRequests.compactMap { $0["method"] as? String }
        if let loadIdx = methods.firstIndex(of: "session/load"),
           let promptIdx = methods.firstIndex(of: "session/prompt") {
            XCTAssertLessThan(loadIdx, promptIdx,
                              "session/load must be sent before session/prompt")
        }

        // Verify session is now materialized
        XCTAssertTrue(manager.isSessionMaterialized("orphaned-session-1"))
    }

    // MARK: - Gateway list and load, and the connect deadline

    /// A socket whose handshake never completes, as on a host that accepts the TCP connection and then stays silent.
    private final class SilentWebSocketConnection: WebSocketConnection, @unchecked Sendable {
        func connect(headers: [String : String]) async throws {
            while true { try await Task.sleep(nanoseconds: 1_000_000_000) }
        }

        func send(text: String) async throws {}

        func receive() async throws -> WebSocketEvent {
            while true { try await Task.sleep(nanoseconds: 1_000_000_000) }
        }

        func close() async {}
        func ping() async throws {}
    }

    private struct SilentWebSocketProvider: WebSocketProviding, @unchecked Sendable {
        func makeConnection(url: URL) -> WebSocketConnection {
            SilentWebSocketConnection()
        }
    }

    /// A ServerViewModel on an initialized, recording connection. `gateway` sets the gateway identity the way
    /// the initialize result does.
    private func makeInitializedServer(
        gateway: Bool,
        workingDirectory: String = "/tmp",
        append: @escaping (String) -> Void = { _ in }
    ) async throws -> (RecordingWebSocketConnection, ServerViewModel, ACPClientManager) {
        let connection = RecordingWebSocketConnection()
        let client = ACPClient(
            configuration: .init(endpoint: URL(string: "ws://localhost:1234")!, pingInterval: nil),
            socketProvider: RecordingWebSocketProvider(connection: connection)
        )
        let service = ACPService(client: client)
        try await service.connect()

        let suiteName = "ServerViewModelTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(defaults: defaults, shouldStartNetworkMonitoring: false)
        manager.setServiceForTesting(service)

        Task {
            guard let initRequest = await self.waitForSentRequest(connection: connection, method: "initialize"),
                  let initId = initRequest["id"] as? Int else { return }
            var result: [String: ACP.Value] = [
                "protocolVersion": .number(1),
                "agentCapabilities": .object(["loadSession": .bool(true)])
            ]
            if gateway {
                result["_meta"] = .object([
                    "acpcode/gateway": .object([
                        "version": .string("0.3.0-dev"),
                        "extensions": .array([.string("projects"), .string("sessions")])
                    ])
                ])
            }
            try? self.enqueueResponse(id: initId, result: .object(result), on: connection)
        }
        let initialized = await manager.initializeAndWait(
            payload: ACPInitializationPayload(clientName: "ACP Code iOS", clientVersion: "0.1.0")
        )
        XCTAssertTrue(initialized)

        let serverId = UUID()
        let storage = SessionStorage.inMemory()
        try! storage.saveServer(makeStoredServer(id: serverId))
        let serverViewModel = ServerViewModel(
            id: serverId,
            name: "Local",
            scheme: "ws",
            host: "localhost:1234",
            token: "",
            workingDirectory: workingDirectory,
            connectionManager: manager,
            getService: { manager.service },
            append: append,
            logWire: { _, _ in },
            cacheDelegate: StorageBackedCacheDelegate(storage: storage),
            storage: storage
        )
        serverViewModel.updateGatewayInfo(gateway
            ? GatewayInfo(version: "0.3.0-dev", extensions: ["projects", "sessions"])
            : nil)
        return (connection, serverViewModel, manager)
    }

    private final class MessageLog: @unchecked Sendable {
        var lines: [String] = []
    }

    /// A plain ACP connection with a blank working directory never sends session/new, so it never runs at "/".
    /// The user is told what to set (the same blocked-session path the gateway uses).
    func testBlankPlainACPConnectionDoesNotStartASession() async throws {
        let log = MessageLog()
        let (connection, serverViewModel, _) = try await makeInitializedServer(
            gateway: false,
            workingDirectory: "",
            append: { log.lines.append($0) }
        )

        serverViewModel.sendNewSession()
        try? await Task.sleep(nanoseconds: 300_000_000)

        XCTAssertFalse(hasSentRequest(connection: connection, method: "session/new"),
                       "a blank plain connection must not send session/new")
        XCTAssertTrue(log.lines.contains(plainACPBlankWorkingDirectoryMessage),
                      "the user is told to set a working directory; got \(log.lines)")
    }

    /// The old phone MCP list is kept only to move or delete its entries. Nothing in it goes to an agent (simplify 4.2).
    func testSessionNewCarriesNothingFromTheOldPhoneList() async throws {
        let (connection, serverViewModel, _) = try await makeInitializedServer(gateway: true, workingDirectory: "/w")
        let url = LegacyPhoneMCPStore.fileURL(serverId: serverViewModel.id)
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        let entry: [String: Any] = ["id": UUID().uuidString, "name": "Docs", "transport": "http",
                                    "url": "https://docs.example.com/mcp", "headerNames": [String](),
                                    "envNames": [String](), "isEnabled": true]
        try JSONSerialization.data(withJSONObject: ["servers": [entry]]).write(to: url)
        defer { try? LegacyPhoneMCPStore.removeAll(serverId: serverViewModel.id) }
        XCTAssertEqual(LegacyPhoneMCPStore.entries(serverId: serverViewModel.id).count, 1)

        serverViewModel.sendNewSession(workingDirectory: "/w") // a gateway session names its project (FR-26)

        // A gateway create asks for the projects first.
        let asked = await waitForSentRequest(connection: connection, method: "_acpcode/projects/list")
        let askedId = try XCTUnwrap(asked?["id"] as? Int)
        try enqueueResponse(id: askedId, result: .object(["projects": .array([])]), on: connection)

        let request = await waitForSentRequest(connection: connection, method: "session/new")
        let params = try XCTUnwrap(request?["params"] as? [String: Any])
        XCTAssertEqual((params["mcpServers"] as? [Any])?.count, 0)
    }

    /// A stored "/" connection still starts its session at "/" (no migration of existing connections).
    func testStoredRootConnectionStillStartsASessionAtRoot() async throws {
        let (connection, serverViewModel, _) = try await makeInitializedServer(gateway: false, workingDirectory: "/")

        serverViewModel.sendNewSession()

        let request = await waitForSentRequest(connection: connection, method: "session/new")
        let params = request?["params"] as? [String: Any]
        XCTAssertEqual(params?["cwd"] as? String, "/")
    }

    func testConnectThatNeverCompletesFailsAfterTheDeadlineWithTheMessage() async throws {
        let endpoint = URL(string: "wss://phone.example.test:8443")!
        let client = ACPClient(
            configuration: .init(endpoint: endpoint, pingInterval: nil),
            socketProvider: SilentWebSocketProvider()
        )
        let suiteName = "ServerViewModelTests.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        let manager = ACPClientManager(
            defaults: defaults,
            shouldStartNetworkMonitoring: false,
            serviceFactory: { _, _ in ACPService(client: client) }
        )
        manager.connectDeadline = 0.2

        let connected = await manager.connectAndWait(config: ACPConnectionConfig(endpoint: endpoint))

        XCTAssertFalse(connected)
        XCTAssertFalse(manager.isConnecting, "the spinner must stop")
        guard case .failed(let error) = manager.connectionState else {
            return XCTFail("expected a failed state, got \(manager.connectionState)")
        }
        XCTAssertEqual(
            (error as? LocalizedError)?.errorDescription,
            "Could not reach the gateway at phone.example.test. Check the network, then try again."
        )
    }

    func testGatewayServerSendsNoSessionListAfterInitialize() async throws {
        let (connection, serverViewModel, _) = try await makeInitializedServer(gateway: true)
        var homeRefreshes = 0
        serverViewModel.onGatewayHomeRefresh = { homeRefreshes += 1 }

        serverViewModel.fetchSessionList()
        try await Task.sleep(nanoseconds: 200_000_000)

        XCTAssertFalse(
            hasSentRequest(connection: connection, method: "session/list"),
            "a gateway refuses session/list with 'no project', so none is sent"
        )
        XCTAssertEqual(homeRefreshes, 1, "the list is reloaded through the gateway home instead")
    }

    func testGatewayServerSendsNoSessionLoadWhenSessionIsOpened() async throws {
        let (connection, serverViewModel, _) = try await makeInitializedServer(gateway: true)
        Task {
            guard let subscribe = await self.waitForSentRequest(connection: connection, method: "_acpcode/sessions/subscribe"),
                  let subscribeId = subscribe["id"] as? Int else { return }
            try? self.enqueueResponse(id: subscribeId, result: .object(["headSeq": .int(0)]), on: connection)
        }

        serverViewModel.openSession("gateway-session-1")

        let subscribe = await waitForSentRequest(connection: connection, method: "_acpcode/sessions/subscribe")
        XCTAssertNotNil(subscribe, "opening a gateway session subscribes to it")
        try await Task.sleep(nanoseconds: 100_000_000)
        XCTAssertFalse(
            hasSentRequest(connection: connection, method: "session/load"),
            "a gateway never gets session/load when a session is opened"
        )
    }

    func testPlainServerStillSendsSessionList() async throws {
        let (connection, serverViewModel, _) = try await makeInitializedServer(gateway: false)

        serverViewModel.fetchSessionList()

        let request = await waitForSentRequest(connection: connection, method: "session/list")
        XCTAssertNotNil(request, "a plain ACP server keeps its session/list")
    }
}
