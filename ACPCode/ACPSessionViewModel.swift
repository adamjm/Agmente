import Foundation
import ACPClient
import ACP
#if canImport(UIKit)
import UIKit
#elseif canImport(AppKit)
import AppKit
#endif

/// Delegate protocol for session cache operations.
/// Separates cache storage (owned by delegate) from cache logic (in ACPSessionViewModel).
@MainActor
protocol ACPSessionCacheDelegate: AnyObject {
    /// Save chat messages for a session.
    func saveMessages(_ messages: [ChatMessage], for serverId: UUID, sessionId: String)

    /// Load cached chat messages for a session.
    func loadMessages(for serverId: UUID, sessionId: String) -> [ChatMessage]?

    /// Save stop reason for a session.
    func saveStopReason(_ reason: String, for serverId: UUID, sessionId: String)

    /// Load cached stop reason for a session.
    func loadStopReason(for serverId: UUID, sessionId: String) -> String?

    /// Clear cache for a specific session.
    func clearCache(for serverId: UUID, sessionId: String)

    /// Clear all cache entries for a server.
    func clearCache(for serverId: UUID)

    /// Migrate cache from placeholder session ID to resolved session ID.
    func migrateCache(serverId: UUID, from placeholderId: String, to resolvedId: String)

    /// Check if there are cached messages for a session.
    func hasCachedMessages(serverId: UUID, sessionId: String) -> Bool

    /// Get formatted message preview for session list display.
    func getLastMessagePreview(for serverId: UUID, sessionId: String) -> String?

    /// Load chat from persistent storage (for agents without session/load support).
    func loadChatFromStorage(sessionId: String, serverId: UUID) -> [ChatMessage]

    /// Persist chat to storage if needed (for agents without session/load support).
    func persistChatToStorage(serverId: UUID, sessionId: String)
}

/// Delegate protocol for session events that require app-level handling.
/// Allows ACPSessionViewModel to notify AppViewModel about events without coupling.
@MainActor
protocol ACPSessionEventDelegate: AnyObject {
    /// Called when session mode changes.
    func sessionModeDidChange(_ modeId: String, serverId: UUID, sessionId: String)

    /// Called when stop reason is received and streaming should finish.
    func sessionDidReceiveStopReason(_ reason: String, serverId: UUID, sessionId: String)

    /// Called when session load completes and streaming should finish.
    func sessionLoadDidComplete(serverId: UUID, sessionId: String)
}

@MainActor
final class ACPSessionViewModel: ObservableObject {
    struct Dependencies {
        let getService: () -> ACPService?
        let append: (String) -> Void
        let logWire: (String, ACPWireMessage) -> Void
        /// Test seam: when set, `sendSetModel` uses this instead of the live service.
        var setSessionModel: ((ACPSessionSetModelPayload) async throws -> Void)? = nil
    }

    @Published private(set) var currentModeId: String?
    @Published private(set) var availableModes: [AgentModeOption] = []
    /// Models from the unstable `models` session field (verify: not in upstream ACP schema).
    @Published private(set) var availableModels: [AgentModelOption] = []
    @Published private(set) var currentModelId: String?
    /// Plan, title and usage from session updates (FR-33).
    @Published private(set) var forkMeta = ForkSessionMeta()
    @Published private(set) var sessionConfigOptions: [ACPSessionConfigOption] = []
    @Published private(set) var availableCommands: [SessionCommand] = []
    /// The composer's text. Its own object, so typing does not publish on this view model (see `ComposerDraft`).
    let draft = ComposerDraft()
    var promptText: String {
        get { draft.text }
        set { draft.text = newValue }
    }
    @Published var selectedCommandName: String?
    @Published private(set) var attachedImages: [ImageAttachment] = []
    @Published private(set) var supportsImageAttachment: Bool = false
    /// Every write to `chatMessages` (any mutator, in place or whole-array) runs this `didSet`, which stamps a new
    /// revision (text-performance-plan P2.2). It must not read `oldValue`: that would copy the array on every token.
    @Published private(set) var chatMessages: [ChatMessage] = [] {
        didSet { chatRevision = ChatRevision.next() }
    }
    /// Changes on every write to `chatMessages`. Unique across view models. Deliberately not `@Published`.
    private(set) var chatRevision: UInt64 = ChatRevision.next()
    @Published private(set) var stopReason: String = ""

    /// Scans of `chatMessages` for `hasStreamingMessage`. It counts only real scans, not cache hits.
    private(set) var streamingScanCount = 0
    /// Cached by `chatRevision`. Every write to `chatMessages` stamps a new revision, so a hit is never stale.
    private var streamingCache: (revision: UInt64, value: Bool)?
    private var runningWorkCache: (revision: UInt64, work: RunningWork, approvals: [OpenApproval])?

    weak var cacheDelegate: ACPSessionCacheDelegate?
    weak var eventDelegate: ACPSessionEventDelegate?
    private let dependencies: Dependencies
    private let sessionUpdateHandler = ACPSessionUpdateHandler()
    private var streamingMessageId: UUID?
    private var currentServerId: UUID?
    private var currentSessionId: String?
    private var sessionModeCache: [UUID: [String: String]] = [:] // serverId -> sessionId -> currentModeId
    private var sessionModelCache: [UUID: [String: ACPSessionModelInfo]] = [:] // serverId -> sessionId -> models
    private var pendingPermissionRequests: [ACP.ID: (sessionId: String, toolCallId: String?)] = [:]
    private var pendingApprovalRequests: [JSONRPCID: String?] = [:]
    @Published var activeUserInputRequest: PendingUserInputRequest?
    private var sessionCommandsCache: [UUID: [String: [SessionCommand]]] = [:] // serverId -> sessionId -> available commands
    // Note: chatCache and stopReasonCache moved to AppViewModel (accessed via cacheDelegate)

    init(dependencies: Dependencies) {
        self.dependencies = dependencies
    }

    /// True while a gateway replay applies history. `saveChatState` waits until it ends, then saves once
    /// (docs/design/text-performance-plan.md, P1.3).
    var isReplayingHistory = false

    /// True after a direct (non-gateway) `session/load` cleared the chat, until the person sends a prompt. The
    /// agent sends the history as separate updates, before or after its response, so the chat list follows the
    /// newest rows meanwhile instead of holding the first row that arrived.
    var followsNewestRows = false

    /// True when a message in the transcript is still streaming. Cached by `chatRevision`.
    var hasStreamingMessage: Bool {
        if let cache = streamingCache, cache.revision == chatRevision {
            return cache.value
        }
        streamingScanCount += 1
        let value = chatMessages.contains(where: { $0.isStreaming })
        streamingCache = (chatRevision, value)
        return value
    }

    /// The running tool calls of the current turn (`RunningWorkEvents.work`). Cached by `chatRevision`.
    var runningWork: RunningWork {
        runningWorkState().work
    }

    /// The approvals of the current turn that can be answered from the running strip. Cached by `chatRevision`.
    var runningApprovals: [OpenApproval] {
        runningWorkState().approvals
    }

    private func runningWorkState() -> (work: RunningWork, approvals: [OpenApproval]) {
        if let cache = runningWorkCache, cache.revision == chatRevision {
            return (cache.work, cache.approvals)
        }
        let work = RunningWorkEvents.work(in: chatMessages)
        let approvals = RunningWorkEvents.openApprovals(in: chatMessages)
        runningWorkCache = (chatRevision, work, approvals)
        return (work, approvals)
    }

    /// Gateway history ids (DeterministicMessageID): set for the one event being applied, cleared after it.
    private var idSeed: String?
    private var idCounter = 0

    func beginGatewayEvent(seed: String) {
        idSeed = seed
        idCounter = 0
    }

    func endGatewayEvent() {
        idSeed = nil
        idCounter = 0
    }

    /// An id for a new message or segment: from the event seed when one is set, else random.
    private func nextMessageId() -> UUID {
        guard let idSeed else { return UUID() }
        idCounter += 1
        return DeterministicMessageID.make(seed: "\(idSeed)/\(idCounter)")
    }

    func resetStreamingState() {
        streamingMessageId = nil
    }

    func restoreStreamingState(from messages: [ChatMessage]) {
        streamingMessageId = messages.last(where: { $0.isStreaming })?.id
    }

    func currentStreamingAssistantMessageId() -> UUID? {
        streamingMessageId
    }

    // MARK: - Image Attachments

    var canAttachMoreImages: Bool {
        supportsImageAttachment && attachedImages.count < ImageProcessor.maxAttachments
    }

    func setSupportsImageAttachment(_ supports: Bool) {
        supportsImageAttachment = supports
        if !supports {
            clearImageAttachments()
        }
    }

    func replaceAttachments(_ attachments: [ImageAttachment]) {
        attachedImages = attachments
    }

    @discardableResult
    func addImageAttachment(_ image: UIImage) -> Bool {
        guard canAttachMoreImages else {
            dependencies.append("Cannot attach more images (limit: \(ImageProcessor.maxAttachments))")
            return false
        }

        guard let attachment = ImageProcessor.processImage(image) else {
            dependencies.append("Failed to process image")
            return false
        }

        attachedImages.append(attachment)
        dependencies.append("Attached image (\(attachment.sizeDescription))")
        return true
    }

    func removeImageAttachment(_ id: UUID) {
        attachedImages.removeAll { $0.id == id }
    }

    func clearImageAttachments() {
        attachedImages.removeAll()
    }

    func setCurrentModeId(_ modeId: String?) {
        currentModeId = modeId
    }

    func setAvailableModes(_ modes: [AgentModeOption], currentModeId: String? = nil) {
        availableModes = modes
        if let currentModeId {
            self.currentModeId = currentModeId
        }
    }

    func applySessionConfigOptions(
        _ options: [ACPSessionConfigOption],
        serverId: UUID?,
        sessionId: String
    ) {
        sessionConfigOptions = options

        if let modeInfo = ACPSessionConfigOptionParser.modeInfo(from: options) {
            availableModes = modeInfo.availableModes
            if let modeId = modeInfo.currentModeId {
                currentModeId = modeId
                cacheCurrentMode(serverId: serverId, sessionId: sessionId)
            }
        }
    }

    func visibleConfigOptions() -> [ACPSessionConfigOption] {
        // The model picker is rendered by SessionModelMenu, so its config option is excluded here.
        let modelOptionId = modelConfigOption?.id
        return sessionConfigOptions.filter { !$0.isModeSelector && $0.id != modelOptionId }
    }

    func cacheCurrentMode(serverId: UUID?, sessionId: String) {
        guard let serverId, !sessionId.isEmpty else { return }
        var serverModes = sessionModeCache[serverId] ?? [:]
        if let modeId = currentModeId {
            serverModes[sessionId] = modeId
        } else {
            serverModes.removeValue(forKey: sessionId)
        }
        sessionModeCache[serverId] = serverModes
    }

    func cachedMode(for serverId: UUID, sessionId: String) -> String? {
        sessionModeCache[serverId]?[sessionId]
    }

    func migrateSessionModeCache(for serverId: UUID, from placeholderId: String, to resolvedId: String) {
        guard placeholderId != resolvedId else { return }
        if var serverModes = sessionModeCache[serverId],
           let mode = serverModes[placeholderId],
           serverModes[resolvedId] == nil {
            serverModes[resolvedId] = mode
            sessionModeCache[serverId] = serverModes
        }
    }

    // MARK: - Models (unstable `models` field, verify: not in upstream ACP schema)

    /// Model picker offered as a select config option with category `model` (or id `model`).
    /// When this exists, the app shows it instead of the `models` menu, so a session has one model picker.
    var modelConfigOption: ACPSessionConfigOption? {
        sessionConfigOptions.first { option in
            guard option.isModelSelector, case .select = option.kind else { return false }
            return true
        }
    }

    /// Applies the models from a session response and caches them for the session.
    /// A nil or empty value clears the model state and the cache entry for this session.
    func applySessionModels(_ info: ACPSessionModelInfo?, serverId: UUID?, sessionId: String) {
        guard let info, !info.isEmpty else {
            availableModels = []
            currentModelId = nil
            removeCachedModels(serverId: serverId, sessionId: sessionId)
            return
        }
        availableModels = info.availableModels
        currentModelId = info.currentModelId
        cacheSessionModels(serverId: serverId, sessionId: sessionId)
    }

    /// Restores the cached models for a session, or clears model state when there are none.
    func restoreSessionModels(serverId: UUID, sessionId: String) {
        if let cached = sessionModelCache[serverId]?[sessionId], !cached.isEmpty {
            availableModels = cached.availableModels
            currentModelId = cached.currentModelId
        } else {
            availableModels = []
            currentModelId = nil
        }
    }

    /// Applies the controls stored on this device for a session (fix 1). Models come first, then the mode unless
    /// this run already knows the session's mode, then config options. Each part is parsed by the live parser, so
    /// a stored answer that no longer parses adds nothing and never blocks the session.
    func restoreStoredControls(serverId: UUID, sessionId: String) {
        guard let state = SessionControlStore.state(serverId: serverId, sessionId: sessionId),
              let parsed = ACPSessionResponseParser.parseSessionNew(result: state, fallbackSessionId: sessionId)
        else { return }

        if availableModels.isEmpty, let models = parsed.models, !models.isEmpty {
            availableModels = models.availableModels
            currentModelId = models.currentModelId
        }
        if cachedMode(for: serverId, sessionId: sessionId) == nil, let modes = parsed.modes {
            setAvailableModes(modes.availableModes, currentModeId: modes.currentModeId)
        }
        if sessionConfigOptions.isEmpty, !parsed.configOptions.isEmpty {
            applySessionConfigOptions(parsed.configOptions, serverId: serverId, sessionId: sessionId)
        }
    }

    func cachedModels(for serverId: UUID, sessionId: String) -> ACPSessionModelInfo? {
        sessionModelCache[serverId]?[sessionId]
    }

    func migrateSessionModelCache(for serverId: UUID, from placeholderId: String, to resolvedId: String) {
        guard placeholderId != resolvedId else { return }
        if var serverModels = sessionModelCache[serverId],
           let models = serverModels[placeholderId],
           serverModels[resolvedId] == nil {
            serverModels[resolvedId] = models
            sessionModelCache[serverId] = serverModels
        }
    }

    private func cacheSessionModels(serverId: UUID?, sessionId: String) {
        guard let serverId, !sessionId.isEmpty else { return }
        let info = ACPSessionModelInfo(availableModels: availableModels, currentModelId: currentModelId)
        var serverModels = sessionModelCache[serverId] ?? [:]
        if info.isEmpty {
            serverModels.removeValue(forKey: sessionId)
        } else {
            serverModels[sessionId] = info
        }
        sessionModelCache[serverId] = serverModels
    }

    private func removeCachedModels(serverId: UUID?, sessionId: String) {
        guard let serverId, !sessionId.isEmpty else { return }
        var serverModels = sessionModelCache[serverId] ?? [:]
        serverModels.removeValue(forKey: sessionId)
        sessionModelCache[serverId] = serverModels
    }

    /// Sends `session/set_model`. On success the current model changes; on failure the old model is kept.
    /// Like `sendSetMode`, this is not gated on streaming.
    func sendSetModel(
        _ modelId: String,
        sessionId: String,
        serverId: UUID?
    ) {
        guard !sessionId.isEmpty else {
            dependencies.append("No active session")
            return
        }

        let send: (ACPSessionSetModelPayload) async throws -> Void
        if let override = dependencies.setSessionModel {
            send = override
        } else if let service = dependencies.getService() {
            send = { payload in _ = try await service.setSessionModel(payload) }
        } else {
            dependencies.append("Not connected")
            return
        }

        let payload = ACPSessionSetModelPayload(sessionId: sessionId, modelId: modelId)
        Task { @MainActor in
            do {
                try await send(payload)
                currentModelId = modelId
                cacheSessionModels(serverId: serverId, sessionId: sessionId)
                if let serverId {
                    SessionControlStore.update(serverId: serverId, sessionId: sessionId) {
                        SessionControlPatch.setModel(modelId, in: &$0)
                    }
                }
                dependencies.append("Set model to: \(modelId)")
            } catch {
                dependencies.append("Failed to set model: \(error)")
            }
        }
    }

    // MARK: - Commands

    func resetCommands() {
        availableCommands = []
        selectedCommandName = nil
    }

    func handleAvailableCommandsUpdate(
        _ commands: [SessionCommand],
        serverId: UUID?,
        sessionId: String
    ) {
        availableCommands = commands.map { cmd in
            SessionCommand(id: cmd.id, name: cmd.name, description: cmd.description, inputHint: cmd.inputHint)
        }
        cacheAvailableCommands(serverId: serverId, sessionId: sessionId)
        if let selectedCommandName,
           !availableCommands.contains(where: { $0.name == selectedCommandName }) {
            self.selectedCommandName = nil
        }
    }

    func restoreAvailableCommands(for serverId: UUID, sessionId: String, isNew: Bool) {
        if let cached = sessionCommandsCache[serverId]?[sessionId] {
            availableCommands = cached
        } else if isNew {
            availableCommands = []
        }
        selectedCommandName = nil
    }

    func migrateSessionCommandsCache(for serverId: UUID, from placeholderId: String, to resolvedId: String) {
        guard placeholderId != resolvedId else { return }
        if var serverCommands = sessionCommandsCache[serverId],
           let commands = serverCommands[placeholderId],
           serverCommands[resolvedId] == nil {
            serverCommands[resolvedId] = commands
            sessionCommandsCache[serverId] = serverCommands
        }
    }

    func removeCommands(for serverId: UUID, sessionId: String) {
        var serverCommands = sessionCommandsCache[serverId] ?? [:]
        serverCommands.removeValue(forKey: sessionId)
        sessionCommandsCache[serverId] = serverCommands
    }

    func removeServerCommandsCache(for serverId: UUID) {
        sessionCommandsCache.removeValue(forKey: serverId)
    }

    private func cacheAvailableCommands(serverId: UUID?, sessionId: String) {
        guard let serverId, !sessionId.isEmpty else { return }
        var serverCommands = sessionCommandsCache[serverId] ?? [:]
        serverCommands[sessionId] = availableCommands
        sessionCommandsCache[serverId] = serverCommands
    }

    func sendSetMode(
        _ modeId: String,
        sessionId: String,
        serverId: UUID?
    ) {
        guard let service = dependencies.getService() else {
            dependencies.append("Not connected")
            return
        }
        guard !sessionId.isEmpty else {
            dependencies.append("No active session")
            return
        }

        Task { @MainActor in
            do {
                if let modeOption = sessionConfigOptions.first(where: { $0.isModeSelector }) {
                    let payload = ACPSessionSetConfigOptionPayload(
                        sessionId: sessionId,
                        configId: modeOption.id,
                        value: .string(modeId)
                    )
                    _ = try await service.setSessionConfigOption(payload)
                } else {
                    let payload = ACPSessionSetModePayload(sessionId: sessionId, modeId: modeId)
                    _ = try await service.setSessionMode(payload)
                }
                showPickedMode(modeId, serverId: serverId, sessionId: sessionId)
                dependencies.append("Set mode to: \(modeId)")
            } catch {
                dependencies.append("Failed to set mode: \(error)")
            }
        }
    }

    /// Shows a mode the agent has accepted, and keeps it for the next open.
    func showPickedMode(_ modeId: String, serverId: UUID?, sessionId: String) {
        setCurrentModeId(modeId)
        cacheCurrentMode(serverId: serverId, sessionId: sessionId)
        guard let serverId else { return }
        SessionControlStore.update(serverId: serverId, sessionId: sessionId) {
            SessionControlPatch.setMode(modeId, in: &$0)
        }
    }

    /// Shows a config value the agent has accepted, and keeps it for the next open.
    func showPickedConfigValue(_ value: ACPSessionConfigOptionValue, configId: String, serverId: UUID?, sessionId: String) {
        if let index = sessionConfigOptions.firstIndex(where: { $0.id == configId }) {
            let existing = sessionConfigOptions[index]
            sessionConfigOptions[index] = ACPSessionConfigOption(
                id: existing.id,
                name: existing.name,
                description: existing.description,
                category: existing.category,
                kind: existing.kind,
                currentValue: value
            )
            applySessionConfigOptions(sessionConfigOptions, serverId: serverId, sessionId: sessionId)
        }
        if let serverId {
            SessionControlStore.update(serverId: serverId, sessionId: sessionId) {
                SessionControlPatch.setConfigValue(value.acpValue, configId: configId, in: &$0)
            }
        }
    }

    func sendSetConfigOption(
        configId: String,
        value: ACPSessionConfigOptionValue,
        sessionId: String,
        serverId: UUID?
    ) {
        guard let service = dependencies.getService() else {
            dependencies.append("Not connected")
            return
        }
        guard !sessionId.isEmpty else {
            dependencies.append("No active session")
            return
        }

        let payload = ACPSessionSetConfigOptionPayload(
            sessionId: sessionId,
            configId: configId,
            value: value
        )

        Task { @MainActor in
            do {
                _ = try await service.setSessionConfigOption(payload)
                showPickedConfigValue(value, configId: configId, serverId: serverId, sessionId: sessionId)
                dependencies.append("Updated \(configId)")
            } catch {
                dependencies.append("Failed to update \(configId): \(error)")
            }
        }
    }

    func handleChatUpdate(
        _ params: ACP.Value?,
        activeSessionId: String,
        serverId: UUID?
    ) {
        guard let updateSessionId = ACPSessionUpdateHandler.sessionId(from: params),
              updateSessionId == activeSessionId else { return }

        let events = sessionUpdateHandler.handle(params: params, activeSessionId: activeSessionId)
        for event in events {
            applySessionUpdateEvent(event, serverId: serverId, sessionId: activeSessionId)
        }
    }

    /// Respond to a pending permission request with the user's choice.
    func sendPermissionResponse(requestId: ACP.ID, optionId: String) {
        guard let service = dependencies.getService() else {
            dependencies.append("Not connected")
            return
        }
        if let pending = pendingPermissionRequests.removeValue(forKey: requestId) {
            clearPermissionOptionsForToolCall(pending.toolCallId)
        }

        let response = ACPMessageBuilder.permissionResponseSelected(
            requestId: requestId,
            optionId: optionId
        )

        Task { @MainActor in
            do {
                try await service.sendMessage(response)
                dependencies.logWire("→", response)
                dependencies.append("Permission response: selected \(optionId)")
            } catch {
                dependencies.append("Failed to send permission response: \(error)")
            }
        }
    }

    /// Closes a permission card without answering it: the gateway says it was answered elsewhere or closed.
    /// Nothing is sent to the agent.
    func dismissPermissionRequest(id: ACP.ID) {
        if let pending = pendingPermissionRequests.removeValue(forKey: id) {
            clearPermissionOptionsForToolCall(pending.toolCallId)
        }
    }

    /// Cancel all pending permission requests for a session.
    func cancelPendingPermissionRequests(for sessionIdToCancel: String) {
        guard let service = dependencies.getService() else { return }

        let requestsToCancel = pendingPermissionRequests.filter { $0.value.sessionId == sessionIdToCancel }
        for (requestId, pending) in requestsToCancel {
            pendingPermissionRequests.removeValue(forKey: requestId)
            clearPermissionOptionsForToolCall(pending.toolCallId)

            let response = ACPMessageBuilder.permissionResponseCancelled(requestId: requestId)

            Task { @MainActor in
                do {
                    try await service.sendMessage(response)
                    dependencies.logWire("→", response)
                } catch {
                    dependencies.append("Failed to send cancelled permission response: \(error)")
                }
            }
        }
    }

    /// Handle an incoming permission request from the agent.
    func handlePermissionRequest(_ request: ACP.AnyRequest, projectKind: ApprovalProjectKind = .ordinary) {
        guard let parsed = ACPPermissionRequestParser.parse(params: request.params) else {
            dependencies.append("Invalid permission request: missing params")
            return
        }

        let requestSessionId = parsed.sessionId ?? ""
        let toolCallId = parsed.toolCallId
        let toolTitle = parsed.toolCallTitle
        let toolKind = parsed.toolCallKind
        let requestId = request.id

        let options = parsed.options
        pendingPermissionRequests[requestId] = (sessionId: requestSessionId, toolCallId: toolCallId)
        let productivity = ProductivityToolApproval.review(toolCall: request.params["toolCall"], projectKind: projectKind)

        updateToolCallWithPermission(
            toolCallId: toolCallId,
            title: toolTitle,
            kind: toolKind,
            options: options,
            requestId: requestId,
            productivity: productivity
        )

        dependencies.append("Permission requested for: \(toolTitle) (options: \(options.map { $0.name }.joined(separator: ", ")))")
    }

    func handleSessionUpdateEvents(
        _ params: ACP.Value?,
        activeSessionId: String,
        serverId: UUID?
    ) {
        handleChatUpdate(params, activeSessionId: activeSessionId, serverId: serverId)
    }

    /// Handle fs/read_text_file request from the agent.
    /// iOS client cannot access the agent's remote filesystem, so we return an error.
    func handleFSReadRequest(_ request: ACP.AnyRequest) {
        let path = request.params.objectValue?["path"]?.stringValue ?? "unknown"
        dependencies.append("FS read requested: \(path) - not supported on iOS client")
        sendErrorResponse(
            to: request.id,
            code: -32001,
            message: "Filesystem access not available from iOS client. The file '\(path)' cannot be read."
        )
    }

    /// Handle fs/write_text_file request from the agent.
    func handleFSWriteRequest(_ request: ACP.AnyRequest) {
        let path = request.params.objectValue?["path"]?.stringValue ?? "unknown"
        dependencies.append("FS write requested: \(path) - not supported on iOS client")
        sendErrorResponse(
            to: request.id,
            code: -32001,
            message: "Filesystem access not available from iOS client. The file '\(path)' cannot be written."
        )
    }

    /// Handle terminal requests from the agent.
    /// iOS client cannot provide terminal access, so we return an error.
    func handleTerminalRequest(_ request: ACP.AnyRequest) {
        dependencies.append("Terminal request: \(request.method) - not supported on iOS client")
        sendErrorResponse(
            to: request.id,
            code: -32001,
            message: "Terminal access not available from iOS client."
        )
    }

    /// Send an error response to a request.
    func sendErrorResponse(to requestId: ACP.ID, code: Int, message: String) {
        guard let service = dependencies.getService() else { return }

        let errorResponse = ACPMessageBuilder.errorResponse(requestId: requestId, code: code, message: message)

        Task { @MainActor in
            do {
                try await service.sendMessage(errorResponse)
                dependencies.logWire("→", errorResponse)
            } catch {
                dependencies.append("Failed to send error response: \(error)")
            }
        }
    }

    private func updateToolCallWithPermission(
        toolCallId: String?,
        title: String,
        kind: String?,
        options: [ACPPermissionOption],
        requestId: ACP.ID,
        productivity: ProductivityToolApproval? = nil
    ) {
        if let toolCallId,
           let messageIndex = chatMessages.firstIndex(where: { message in
               message.role == .assistant && message.segments.contains(where: { segment in
                   segment.kind == .toolCall && segment.toolCall?.toolCallId == toolCallId
               })
           }),
           let existingIndex = chatMessages[messageIndex].segments.firstIndex(where: { segment in
               segment.kind == .toolCall && segment.toolCall?.toolCallId == toolCallId
           }) {
            chatMessages[messageIndex].segments[existingIndex].toolCall?.permissionOptions = options
            chatMessages[messageIndex].segments[existingIndex].toolCall?.acpPermissionRequestId = requestId
            chatMessages[messageIndex].segments[existingIndex].toolCall?.status = "awaiting_permission"
            chatMessages[messageIndex].segments[existingIndex].toolCall?.productivityApproval = productivity
            rebuildAssistantContent(at: messageIndex)
            saveChatState()
            return
        }

        let index = ensureStreamingAssistantMessage()
        guard index >= 0, index < chatMessages.count else { return }

        if let toolCallId,
           let existingIndex = chatMessages[index].segments.firstIndex(where: { segment in
               segment.kind == .toolCall && segment.toolCall?.toolCallId == toolCallId
           }) {
            chatMessages[index].segments[existingIndex].toolCall?.permissionOptions = options
            chatMessages[index].segments[existingIndex].toolCall?.acpPermissionRequestId = requestId
            chatMessages[index].segments[existingIndex].toolCall?.status = "awaiting_permission"
            chatMessages[index].segments[existingIndex].toolCall?.productivityApproval = productivity
        } else {
            var toolCall = ToolCallDisplay(toolCallId: toolCallId, title: title, kind: kind, status: "awaiting_permission")
            toolCall.permissionOptions = options
            toolCall.acpPermissionRequestId = requestId
            toolCall.productivityApproval = productivity
            chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: .toolCall, text: title, toolCall: toolCall))
        }

        rebuildAssistantContent(at: index)
        saveChatState()
    }

    func updateToolCallWithApproval(
        toolCallId: String?,
        title: String,
        kind: String?,
        requestId: JSONRPCID,
        approvalKind: String?,
        reason: String?,
        command: String?,
        cwd: String?
    ) {
        pendingApprovalRequests[requestId] = toolCallId

        if let toolCallId,
           let messageIndex = chatMessages.firstIndex(where: { message in
               message.role == .assistant && message.segments.contains(where: { segment in
                   segment.kind == .toolCall && segment.toolCall?.toolCallId == toolCallId
               })
           }),
           let existingIndex = chatMessages[messageIndex].segments.firstIndex(where: { segment in
               segment.kind == .toolCall && segment.toolCall?.toolCallId == toolCallId
           }) {
            var toolCall = chatMessages[messageIndex].segments[existingIndex].toolCall
            toolCall?.status = "awaiting_permission"
            toolCall?.approvalRequestId = requestId
            toolCall?.approvalKind = approvalKind
            toolCall?.approvalReason = reason
            toolCall?.approvalCommand = command
            toolCall?.approvalCwd = cwd
            if let toolCall, !toolCall.title.isEmpty {
                chatMessages[messageIndex].segments[existingIndex].toolCall = toolCall
            } else if let toolCall {
                var updatedToolCall = toolCall
                updatedToolCall.title = title
                chatMessages[messageIndex].segments[existingIndex].toolCall = updatedToolCall
                chatMessages[messageIndex].segments[existingIndex].text = title
            }
            rebuildAssistantContent(at: messageIndex)
            saveChatState()
            return
        }

        let index = ensureStreamingAssistantMessage()
        guard index >= 0, index < chatMessages.count else { return }

        if let toolCallId,
           let existingIndex = chatMessages[index].segments.firstIndex(where: { segment in
               segment.kind == .toolCall && segment.toolCall?.toolCallId == toolCallId
           }) {
            var toolCall = chatMessages[index].segments[existingIndex].toolCall
            toolCall?.status = "awaiting_permission"
            toolCall?.approvalRequestId = requestId
            toolCall?.approvalKind = approvalKind
            toolCall?.approvalReason = reason
            toolCall?.approvalCommand = command
            toolCall?.approvalCwd = cwd
            chatMessages[index].segments[existingIndex].toolCall = toolCall
        } else {
            var toolCall = ToolCallDisplay(toolCallId: toolCallId, title: title, kind: kind, status: "awaiting_permission")
            toolCall.approvalRequestId = requestId
            toolCall.approvalKind = approvalKind
            toolCall.approvalReason = reason
            toolCall.approvalCommand = command
            toolCall.approvalCwd = cwd
            chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: .toolCall, text: title, toolCall: toolCall))
        }

        rebuildAssistantContent(at: index)
        saveChatState()
    }

    func clearApprovalRequest(_ requestId: JSONRPCID) {
        let toolCallId = pendingApprovalRequests.removeValue(forKey: requestId) ?? nil
        clearApprovalForToolCall(toolCallId)
    }

    private func clearPermissionOptionsForToolCall(_ toolCallId: String?) {
        var updatedIndexes: [Int] = []

        for msgIndex in chatMessages.indices {
            guard chatMessages[msgIndex].role == .assistant else { continue }
            for segIndex in chatMessages[msgIndex].segments.indices {
                let segment = chatMessages[msgIndex].segments[segIndex]
                if segment.kind == .toolCall,
                   (toolCallId == nil || segment.toolCall?.toolCallId == toolCallId),
                   segment.toolCall?.permissionOptions != nil {
                    chatMessages[msgIndex].segments[segIndex].toolCall?.permissionOptions = nil
                    chatMessages[msgIndex].segments[segIndex].toolCall?.acpPermissionRequestId = nil
                    if chatMessages[msgIndex].segments[segIndex].toolCall?.status == "awaiting_permission" {
                        chatMessages[msgIndex].segments[segIndex].toolCall?.status = "pending"
                    }
                    updatedIndexes.append(msgIndex)
                }
            }
        }

        guard !updatedIndexes.isEmpty else { return }
        for index in Set(updatedIndexes) {
            rebuildAssistantContent(at: index)
        }
        saveChatState()
    }

    private func clearApprovalForToolCall(_ toolCallId: String?) {
        var updatedIndexes: [Int] = []

        for msgIndex in chatMessages.indices {
            guard chatMessages[msgIndex].role == .assistant else { continue }
            for segIndex in chatMessages[msgIndex].segments.indices {
                guard chatMessages[msgIndex].segments[segIndex].kind == .toolCall else { continue }
                guard toolCallId == nil || chatMessages[msgIndex].segments[segIndex].toolCall?.toolCallId == toolCallId else { continue }
                guard chatMessages[msgIndex].segments[segIndex].toolCall?.approvalRequestId != nil else { continue }

                if chatMessages[msgIndex].segments[segIndex].toolCall?.status == "awaiting_permission" {
                    chatMessages[msgIndex].segments[segIndex].toolCall?.status = "pending"
                }
                chatMessages[msgIndex].segments[segIndex].toolCall?.approvalRequestId = nil
                chatMessages[msgIndex].segments[segIndex].toolCall?.approvalKind = nil
                chatMessages[msgIndex].segments[segIndex].toolCall?.approvalReason = nil
                chatMessages[msgIndex].segments[segIndex].toolCall?.approvalCommand = nil
                chatMessages[msgIndex].segments[segIndex].toolCall?.approvalCwd = nil
                updatedIndexes.append(msgIndex)
            }
        }

        guard !updatedIndexes.isEmpty else { return }
        for index in Set(updatedIndexes) {
            rebuildAssistantContent(at: index)
        }
        saveChatState()
    }

    private func applySessionUpdateEvent(
        _ event: ACPSessionUpdateEvent,
        serverId: UUID?,
        sessionId: String
    ) {
        switch event {
        case .agentThought(let text):
            appendAssistantText(text, kind: .thought)

        case .userMessage(let text):
            appendUserChunk(text)

        case .agentMessage(let text):
            appendAssistantText(text, kind: .message)

        case .media(let block):
            appendMediaDecodingOffMain(block)

        case .toolCall(let info):
            appendToolCall(
                toolCallId: info.toolCallId,
                title: info.title,
                kind: info.kind,
                status: info.status
            )

        case .toolCallUpdate(let update):
            applyToolCallUpdate(update)

        case .modeChange(let modeId):
            currentModeId = modeId
            cacheCurrentMode(serverId: serverId, sessionId: sessionId)
            // Notify delegate about mode change
            if let serverId = serverId {
                eventDelegate?.sessionModeDidChange(modeId, serverId: serverId, sessionId: sessionId)
            }

        case .configOptionsUpdate(let options):
            applySessionConfigOptions(options, serverId: serverId, sessionId: sessionId)
            dependencies.append("Config options updated (\(options.count))")

        case .availableCommandsUpdate(let commands):
            handleAvailableCommandsUpdate(
                commands,
                serverId: serverId,
                sessionId: sessionId
            )
            dependencies.append("Available commands updated (\(commands.count))")

        case .planUpdate, .planRemoved, .sessionInfo, .usage:
            forkMeta.apply(event)
        }
    }

    private func applyToolCallUpdate(_ update: ACPToolCallUpdate) {
        guard !chatMessages.isEmpty else { return }
        let index = ensureStreamingAssistantMessage()

        var targetIndex: Int?

        if let toolCallId = update.toolCallId,
           let existingIndex = chatMessages[index].segments.firstIndex(where: { segment in
               segment.kind == .toolCall && segment.toolCall?.toolCallId == toolCallId
           }) {
            targetIndex = existingIndex
        } else if let toolCallId = update.toolCallId, let title = update.title, !title.isEmpty {
            let display = ToolCallDisplay(toolCallId: toolCallId, title: title, kind: update.kind, status: update.status)
            chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: .toolCall, text: title, toolCall: display))
            targetIndex = chatMessages[index].segments.indices.last
        } else if let fallbackIndex = chatMessages[index].segments.lastIndex(where: { $0.kind == .toolCall }) {
            let incomingTitle = update.title?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let incomingKind = update.kind?.trimmingCharacters(in: .whitespacesAndNewlines)
            let existingTitle = chatMessages[index].segments[fallbackIndex].toolCall?.title.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let existingKind = chatMessages[index].segments[fallbackIndex].toolCall?.kind?.trimmingCharacters(in: .whitespacesAndNewlines)
            let titleDiffers = !incomingTitle.isEmpty && incomingTitle != existingTitle
            let kindDiffers = incomingKind != nil && incomingKind != existingKind

            if titleDiffers || kindDiffers {
                if !incomingTitle.isEmpty {
                    let display = ToolCallDisplay(toolCallId: update.toolCallId, title: incomingTitle, kind: update.kind, status: update.status)
                    chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: .toolCall, text: incomingTitle, toolCall: display))
                    targetIndex = chatMessages[index].segments.indices.last
                }
            } else {
                targetIndex = fallbackIndex
            }
        } else if let title = update.title, !title.isEmpty {
            let display = ToolCallDisplay(toolCallId: update.toolCallId, title: title, kind: update.kind, status: update.status)
            chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: .toolCall, text: title, toolCall: display))
            targetIndex = chatMessages[index].segments.indices.last
        }

        guard let resolvedIndex = targetIndex else { return }

        if var toolCall = chatMessages[index].segments[resolvedIndex].toolCall {
            toolCall.status = update.status ?? toolCall.status
            toolCall.kind = update.kind ?? toolCall.kind
            toolCall.title = update.title ?? toolCall.title
            chatMessages[index].segments[resolvedIndex].toolCall = toolCall
            if let title = update.title, !title.isEmpty {
                chatMessages[index].segments[resolvedIndex].text = title
            }
        }

        if let output = update.output {
            chatMessages[index].segments[resolvedIndex].toolCall?.output = output
        }

        rebuildAssistantContent(at: index)
        saveChatState()
    }

    private func appendUserChunk(_ text: String) {
        guard !text.isEmpty else { return }

        let sanitized = ChatMessage.sanitizedUserContent(text)
        let didStrip = sanitized != text

        if streamingMessageId != nil {
            if let streamingIndex = chatMessages.firstIndex(where: { $0.id == streamingMessageId }),
               streamingIndex > 0,
               chatMessages[streamingIndex - 1].role == .user,
               chatMessages[streamingIndex - 1].content.contains(text) {
                return
            }
            finishStreamingMessage()
        }

        if let last = chatMessages.indices.last, chatMessages[last].role == .user {
            if didStrip {
                chatMessages[last].content = sanitized
            } else {
                chatMessages[last].content.append(text)
            }
        } else {
            let content = didStrip ? sanitized : text
            chatMessages.append(ChatMessage(id: nextMessageId(), role: .user, content: content, isStreaming: false))
        }
        saveChatState()
    }

    func appendMedia(_ item: ForkMediaItem) {
        let index = ensureStreamingAssistantMessage()
        chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: .message, text: item.fallbackText, media: item))
        rebuildAssistantContent(at: index)
        saveChatState()
    }

    /// Image bytes are decoded off the main actor. The row is added at once as a placeholder, so the order of the
    /// chat is the order the agent sent, and the decoded image replaces the placeholder when it is ready.
    func appendMediaDecodingOffMain(_ block: ACPMediaBlock) {
        guard ForkMediaIngest.needsDecode(block) else {
            appendMedia(ForkMediaIngest.item(for: block))
            return
        }
        let pending = ForkMediaItem(content: ForkMediaIngest.pendingImage.content)
        appendMedia(pending)
        let pendingId = pending.id
        Task { [weak self] in
            let decoded = await Task.detached(priority: .userInitiated) {
                ForkMediaIngest.item(for: block)
            }.value
            self?.replaceMedia(pendingId: pendingId, with: decoded)
        }
    }

    /// Puts the decoded item where its placeholder was. A chat that changed meanwhile (cleared, another session)
    /// has no such placeholder, and nothing changes.
    func replaceMedia(pendingId: UUID, with decoded: ForkMediaItem) {
        guard let messageIndex = chatMessages.firstIndex(where: { message in
            message.segments.contains { $0.media?.id == pendingId }
        }), let segmentIndex = chatMessages[messageIndex].segments.firstIndex(where: { $0.media?.id == pendingId }) else {
            return
        }
        let resolved = decoded.replacing(pending: pendingId)
        chatMessages[messageIndex].segments[segmentIndex].text = resolved.fallbackText
        chatMessages[messageIndex].segments[segmentIndex].media = resolved
        rebuildAssistantContent(at: messageIndex)
        saveChatState()
    }

    func appendAssistantText(_ text: String, kind: AssistantSegment.Kind) {
        guard !text.isEmpty else { return }
        let index = ensureStreamingAssistantMessage()

        if kind == .message, chatMessages[index].segments.isEmpty {
            let existing = chatMessages[index].content.trimmingCharacters(in: .whitespacesAndNewlines)
            if !existing.isEmpty {
                // Resume snapshots can restore plain assistant content without segments.
                // Seed a message segment first so subsequent deltas append instead of replacing content.
                chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: .message, text: chatMessages[index].content))
            }
        }

        if let lastIndex = chatMessages[index].segments.indices.last,
           chatMessages[index].segments[lastIndex].kind == kind,
           chatMessages[index].segments[lastIndex].toolCall == nil,
           chatMessages[index].segments[lastIndex].media == nil {
            let lastText = chatMessages[index].segments[lastIndex].text
            if lastText.hasSuffix("characters)") {
                chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: kind, text: text))
            } else {
                chatMessages[index].segments[lastIndex].text.append(text)
            }
        } else {
            chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: kind, text: text))
        }
        rebuildAssistantContent(at: index)
        saveChatState()
    }

    func addAssistantSegments(_ segments: [AssistantSegment]) {
        guard !segments.isEmpty else { return }
        let message = ChatMessage(id: nextMessageId(), role: .assistant, content: "", isStreaming: false, segments: segments)
        chatMessages.append(message)
        let index = chatMessages.indices.last ?? 0
        rebuildAssistantContent(at: index)
        saveChatState()
    }

    /// Finalizes a plan segment with the complete text (used on item/completed).
    func completePlanItem(id: String?, text: String) {
        let index = ensureStreamingAssistantMessage()
        // Replace existing plan segment or append new one
        if let lastIndex = chatMessages[index].segments.indices.last,
           chatMessages[index].segments[lastIndex].kind == .plan {
            chatMessages[index].segments[lastIndex].text = text
        } else {
            chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: .plan, text: text))
        }
        rebuildAssistantContent(at: index)
        saveChatState()
    }

    /// Stores a pending user input request from the server, presented as a sheet.
    func addUserInputRequest(requestId: JSONRPCID, questions: [UserInputQuestion]) {
        let request = PendingUserInputRequest(requestId: requestId, questions: questions)
        activeUserInputRequest = request
    }

    func upsertToolCallFromAppServer(
        toolCallId: String?,
        title: String?,
        kind: String?,
        status: String?,
        output: String?
    ) {
        let update = ACPToolCallUpdate(
            toolCallId: toolCallId,
            status: status,
            title: title,
            kind: kind,
            output: output
        )
        applyToolCallUpdate(update)
    }

    private func appendToolCall(toolCallId: String?, title: String, kind: String?, status: String) {
        let index = ensureStreamingAssistantMessage()

        if let toolCallId = toolCallId,
           let existingIndex = chatMessages[index].segments.firstIndex(where: { $0.toolCall?.toolCallId == toolCallId }) {
            var existingSegment = chatMessages[index].segments[existingIndex]
            if var existingToolCall = existingSegment.toolCall {
                if !title.isEmpty {
                    existingToolCall.title = title
                }
                if let kind = kind, !kind.isEmpty {
                    existingToolCall.kind = kind
                }
                existingToolCall.status = status
                existingSegment.toolCall = existingToolCall

                let summary: String
                if let kind = existingToolCall.kind, !kind.isEmpty {
                    summary = "[\(kind)] \(existingToolCall.title)"
                } else {
                    summary = existingToolCall.title
                }
                existingSegment.text = summary
                chatMessages[index].segments[existingIndex] = existingSegment

                if status == "in_progress" || status == "pending" {
                    chatMessages[index].isStreaming = true
                }

                rebuildAssistantContent(at: index)
                saveChatState()
                return
            }
        }

        let summary: String
        if let kind = kind {
            summary = "[\(kind)] \(title)"
        } else {
            summary = title
        }
        let toolCall = ToolCallDisplay(toolCallId: toolCallId, title: title, kind: kind, status: status)
        chatMessages[index].segments.append(AssistantSegment(id: nextMessageId(), kind: .toolCall, text: summary, toolCall: toolCall))

        if status == "in_progress" || status == "pending" {
            chatMessages[index].isStreaming = true
        }

        rebuildAssistantContent(at: index)
        saveChatState()
    }

    func ensureStreamingAssistantMessage() -> Int {
        if let streamingId = streamingMessageId,
           let index = chatMessages.firstIndex(where: { $0.id == streamingId && $0.role == .assistant }) {
            // If a newer user prompt exists after the current streaming assistant row,
            // this pointer is stale (commonly after reopen/merge). Start a fresh
            // streaming assistant row at the tail so deltas attach to the latest turn.
            if let lastUserIndex = chatMessages.lastIndex(where: { $0.role == .user }),
               lastUserIndex > index {
                chatMessages[index].isStreaming = false
            } else {
                return index
            }
        }

        let message = ChatMessage(id: nextMessageId(), role: .assistant, content: "", isStreaming: true)
        chatMessages.append(message)
        streamingMessageId = message.id
        return chatMessages.indices.last ?? 0
    }

    /// Rebinds streaming state to a specific assistant message.
    /// If `messageId` is nil, all assistant messages are marked non-streaming.
    func bindStreamingAssistantMessage(to messageId: UUID?) {
        var didChange = false
        for index in chatMessages.indices {
            guard chatMessages[index].role == .assistant else { continue }
            let shouldStream = (chatMessages[index].id == messageId)
            if chatMessages[index].isStreaming != shouldStream {
                chatMessages[index].isStreaming = shouldStream
                didChange = true
            }
        }
        if streamingMessageId != messageId {
            streamingMessageId = messageId
            didChange = true
        }
        if didChange {
            saveChatState()
        }
    }

    func rebuildAssistantContent(at index: Int) {
        guard chatMessages.indices.contains(index) else { return }
        let segments = chatMessages[index].segments
        guard !segments.isEmpty else { return }

        let lines = segments.compactMap { segment -> String? in
            switch segment.kind {
            case .message, .thought:
                return segment.text
            case .toolCall:
                let displayTitle: String
                if let toolCall = segment.toolCall, let kind = toolCall.kind, !kind.isEmpty {
                    displayTitle = "[\(kind)] \(toolCall.title)"
                } else {
                    displayTitle = segment.toolCall?.title ?? segment.text
                }
                let displayContent = displayTitle
                guard !displayContent.isEmpty else { return nil }
                if let status = segment.toolCall?.status, !status.isEmpty {
                    return "Tool call: \(displayContent) (\(status))"
                }
                return "Tool call: \(displayContent)"
            case .plan:
                return segment.text
            }
        }

        chatMessages[index].content = lines.joined(separator: "\n")
    }

    func finishStreamingMessage() {
        guard let streamingId = streamingMessageId, let index = chatMessages.firstIndex(where: { $0.id == streamingId }) else {
            streamingMessageId = nil
            saveChatState()
            return
        }
        chatMessages[index].isStreaming = false
        streamingMessageId = nil
        saveChatState()
    }

    func abandonStreamingMessage() {
        guard let streamingId = streamingMessageId,
              let index = chatMessages.firstIndex(where: { $0.id == streamingId }) else {
            streamingMessageId = nil
            saveChatState()
            return
        }

        let message = chatMessages[index]
        if message.segments.isEmpty && message.content.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            chatMessages.remove(at: index)
        } else {
            chatMessages[index].isStreaming = false
        }
        streamingMessageId = nil
        saveChatState()
    }

    // MARK: - Message Composition Helpers

    /// Adds a user message to the chat with optional images.
    func addUserMessage(content: String, images: [ChatImageData]) {
        let sanitizedContent = ChatMessage.sanitizedUserContent(content)
        let message = ChatMessage(id: nextMessageId(), role: .user, content: sanitizedContent, isStreaming: false, images: images)
        followsNewestRows = false
        chatMessages.append(message)
        saveChatState()
    }

    /// Adds a completed assistant message to the chat.
    func addAssistantMessage(_ content: String) {
        let message = ChatMessage(id: nextMessageId(), role: .assistant, content: content, isStreaming: false)
        chatMessages.append(message)
        saveChatState()
    }

    /// Adds a system message (informational, not error) to the chat.
    func addSystemMessage(_ content: String) {
        let message = ChatMessage(id: nextMessageId(), role: .system, content: content, isStreaming: false, isError: false)
        chatMessages.append(message)
        saveChatState()
    }

    /// Starts a new streaming assistant response.
    func startNewStreamingResponse() {
        let streaming = ChatMessage(id: nextMessageId(), role: .assistant, content: "", isStreaming: true)
        chatMessages.append(streaming)
        streamingMessageId = streaming.id
        restoreStreamingState(from: chatMessages)
        saveChatState()
    }

    /// Adds a system error message to the chat.
    func addSystemErrorMessage(_ message: String) {
        chatMessages.append(ChatMessage(id: nextMessageId(), role: .system, content: message, isStreaming: false, isError: true))
        saveChatState()
    }

    // MARK: - Chat State Management

    /// Set the current session context for state management.
    func setSessionContext(serverId: UUID?, sessionId: String?) {
        currentServerId = serverId
        currentSessionId = sessionId
    }

    /// Save current chat messages and stop reason to cache.
    func saveChatState() {
        guard !isReplayingHistory else { return }
        guard let serverId = currentServerId, let sessionId = currentSessionId, !sessionId.isEmpty else { return }

        ChatPerf.interval("saveChatState") {
            // Save to cache via delegate
            cacheDelegate?.saveMessages(chatMessages, for: serverId, sessionId: sessionId)
            if !stopReason.isEmpty {
                cacheDelegate?.saveStopReason(stopReason, for: serverId, sessionId: sessionId)
            }

            // Persist to storage if needed (for agents without session/load support)
            cacheDelegate?.persistChatToStorage(serverId: serverId, sessionId: sessionId)
        }
    }

    /// Load chat messages and stop reason from cache or storage.
    func loadChatState(serverId: UUID, sessionId: String, canLoadFromStorage: Bool) {
        currentServerId = serverId
        currentSessionId = sessionId

        // Check cache first via delegate
        if let cachedChat = cacheDelegate?.loadMessages(for: serverId, sessionId: sessionId) {
            chatMessages = cachedChat
        } else if canLoadFromStorage {
            let storedMessages = cacheDelegate?.loadChatFromStorage(sessionId: sessionId, serverId: serverId) ?? []
            if !storedMessages.isEmpty {
                chatMessages = storedMessages
                // Populate cache via delegate
                cacheDelegate?.saveMessages(storedMessages, for: serverId, sessionId: sessionId)
                dependencies.append("Restored \(storedMessages.count) message(s) from local storage")
            } else {
                chatMessages = []
            }
        } else {
            chatMessages = []
        }

        // Load stop reason from cache via delegate
        if let cachedStop = cacheDelegate?.loadStopReason(for: serverId, sessionId: sessionId) {
            stopReason = cachedStop
        } else {
            stopReason = ""
        }

        restoreStreamingState(from: chatMessages)
    }

    /// Reset chat state (clear messages and stop reason).
    func resetChatState() {
        chatMessages = []
        forkMeta = ForkSessionMeta()
        stopReason = ""
        streamingMessageId = nil
        currentServerId = nil
        currentSessionId = nil
    }

    /// Set stop reason and save to cache.
    func setStopReason(_ reason: String) {
        stopReason = reason
        saveChatState()
    }

    /// Handle stop reason received from server.
    func handleStopReason(_ reason: String, serverId: UUID, sessionId: String) {
        setStopReason(reason)
        finishStreamingMessage()
        // Notify delegate
        eventDelegate?.sessionDidReceiveStopReason(reason, serverId: serverId, sessionId: sessionId)
    }

    /// Handle session load completion.
    func handleSessionLoadCompleted(serverId: UUID, sessionId: String) {
        finishStreamingMessage()
        // Notify delegate
        eventDelegate?.sessionLoadDidComplete(serverId: serverId, sessionId: sessionId)
    }

    /// Set chat messages directly (for backward compatibility).
    func setChatMessages(_ messages: [ChatMessage]) {
        chatMessages = messages
        restoreStreamingState(from: messages)
    }
}
