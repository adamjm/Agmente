import Foundation
import SwiftUI
import Combine
import ACPClient
import ACP

/// Phase 2: ServerViewModel
/// Each server has its own ServerViewModel instance managing:
/// - Connection state and lifecycle
/// - Sessions for this server
/// - Server configuration
@MainActor
final class ServerViewModel: ObservableObject, Identifiable, ServerViewModelProtocol {
    // `ACP` also defines `SessionSummary`; keep local usages pinned to ACPClient.
    typealias SessionSummary = ACPClientSessionSummary

    // MARK: - Server Configuration

    let id: UUID
    @Published var name: String
    @Published var scheme: String
    @Published var host: String
    @Published var token: String
    @Published var cfAccessClientId: String
    @Published var cfAccessClientSecret: String
    @Published var workingDirectory: String

    var endpointURLString: String {
        "\(scheme)://\(host)"
    }

    // MARK: - Connection State

    /// Connection state delegated to connectionManager.
    var connectionState: ACPConnectionState { connectionManager.connectionState }
    /// Whether a connection attempt is in progress.
    var isConnecting: Bool { connectionManager.isConnecting }
    /// Whether network is available.
    var isNetworkAvailable: Bool { connectionManager.isNetworkAvailable }
    /// Last successful connection timestamp.
    var lastConnectedAt: Date? { connectionManager.lastConnectedAt }
    /// Whether initialize has completed for the current connection.
    var isInitialized: Bool { connectionManager.isInitialized }

    // MARK: - Sessions

    /// Dictionary of session view models keyed by session ID (from Phase 1)
    private var sessionViewModels: [String: ACPSessionViewModel] = [:]

    @Published var sessionList: [String] = []
    @Published var sessionSummaries: [SessionSummary] = []
    @Published var selectedSessionId: String?
    @Published var sessionId: String = ""

    /// Returns the SessionViewModel for the currently selected session.
    var currentSessionViewModel: ACPSessionViewModel? {
        guard let sessionId = selectedSessionId, !sessionId.isEmpty else { return nil }

        if sessionViewModels[sessionId] == nil {
            let viewModel = createSessionViewModel(for: sessionId)
            sessionViewModels[sessionId] = viewModel
        }

        return sessionViewModels[sessionId]
    }

    var isStreaming: Bool {
        currentSessionViewModel?.hasStreamingMessage ?? false
    }

    /// True when the active session hasn't been materialized on the server yet.
    var isPendingSession: Bool {
        pendingLocalSessions.contains(sessionId)
    }

    // MARK: - Agent Info & Modes

    @Published private(set) var agentInfo: AgentProfile?
    @Published private(set) var availableModes: [AgentModeOption] = []
    @Published private(set) var initializationSummary: String = "Not initialized"
    /// Why the last session create failed. The placeholder is gone by then, so the home shows this as an alert.
    @Published private(set) var sessionCreateError: String?
    /// The typed first message of a session that could not be created, so the person can copy it (simplify 5).
    @Published private(set) var unsentFirstMessage: String?
    /// The typed first message of each session still being created.
    private var pendingFirstMessages: [String: String] = [:]

    /// The default mode ID from the initialize response, applied to new sessions.
    private(set) var defaultModeId: String?

    /// Update agent info after initialization. Called by AppViewModel to sync capabilities.
    func updateAgentInfo(_ info: AgentProfile) {
        self.agentInfo = info
        self.availableModes = info.modes
        
        // Propagate capability changes to all active session view models
        let supportsImages = info.capabilities.promptCapabilities.image
        for viewModel in sessionViewModels.values {
            viewModel.setSupportsImageAttachment(supportsImages)
        }
    }

    /// Update connected protocol after initialization. Called by AppViewModel.
    func updateConnectedProtocol(_ proto: ACPConnectedProtocol?) {
        self.connectedProtocol = proto
    }

    // MARK: - Private State

    /// Connection manager handles network monitoring, reconnection, and connection lifecycle.
    private let connectionManager: ACPClientManager
    /// Convenience accessor for the active service.
    private var service: ACPService? { connectionManager.service }
    /// A client for the gateway's `_acpcode/*` methods on the current connection (nil when not connected).
    var gatewayClient: GatewayClient? { service.map { GatewayClient($0) } }
    /// The live ACP service, nil when not connected. Used to tell one connection from another (D-142).
    var currentACPService: ACPService? { service }

    // MARK: - ACPCode gateway (D-026, D-028, D-029)

    /// Set from `initialize` when the server is the gateway.
    @Published private(set) var gatewayInfo: GatewayInfo?
    /// Per session, the last gateway event applied (in memory only: a cold start replays from 0).
    private var gatewaySequences: [String: GatewaySequence] = [:]
    /// Per session, the text of the prompt this device just sent, until the gateway's event for it arrives.
    private var gatewayPromptEchoes: [String: String] = [:]

    /// The gateway logs a prompt as a turn_started event and sends it back to this device too. The
    /// device already shows its own message, so it notes the text here and skips that one event.
    func rememberLocalPromptForGatewayEcho(sessionId: String, text: String) {
        guard isGatewayServer else { return }
        gatewayPromptEchoes[sessionId] = text
    }

    /// True once, for the `turn_started` event that is this device's own prompt coming back.
    func consumeGatewayPromptEcho(sessionId: String, text: String) -> Bool {
        guard let sent = gatewayPromptEchoes[sessionId], sent == text else { return false }
        gatewayPromptEchoes.removeValue(forKey: sessionId)
        return true
    }

    /// True once the initialize result has been applied (by `updateGatewayInfo`). Until then
    /// `isGatewayServer` is only a guess, so no session/list is sent.
    private(set) var hasAppliedInitializeResult = false

    /// The gateway flag, or nil while it is not known yet.
    private var gatewayFlagIfApplied: Bool? { hasAppliedInitializeResult ? isGatewayServer : nil }

    /// The server was edited to another endpoint: it has not answered `initialize` yet.
    func forgetGatewayInfo() {
        gatewayInfo = nil
        hasAppliedInitializeResult = false
    }

    func updateGatewayInfo(_ info: GatewayInfo?) {
        gatewayInfo = info
        hasAppliedInitializeResult = true
    }

    /// True when the server is the gateway and offers `_acpcode/sessions/subscribe`. A gateway never
    /// gets `session/load` or `session/resume` from the app: it answers a reopen from its log (FR-20).
    var isGatewayServer: Bool { gatewayInfo?.supports("sessions") == true }

    /// Decides what to do with an event of a session: apply it, drop a repeat, or resubscribe after a gap.
    func acceptGatewayEvent(sessionId: String, seq: Int) -> GatewaySequence.Decision {
        var sequence = gatewaySequences[sessionId] ?? GatewaySequence()
        let decision = sequence.accept(seq)
        gatewaySequences[sessionId] = sequence
        return decision
    }

    func gatewayLastSeq(for sessionId: String) -> Int {
        gatewaySequences[sessionId]?.lastSeq ?? 0
    }

    /// The replay span of each subscribed session (text-performance-plan P1.3).
    private var gatewayReplayWindows: [String: GatewayReplayWindow] = [:]

    /// Tail replay (goals plan 23.5, part D): how much of each session's log is loaded, where its loaded events
    /// start, and the turns before that point (added to every turn number the gateway is asked about).
    private var gatewayTailLoads: [String: GatewayTailLoad] = [:]
    private var gatewayFirstSeqs: [String: Int] = [:]
    private var gatewayTurnOffsets: [String: Int] = [:]
    /// Set by the app: applies the session state that the gateway sends before a tail (commands, mode, title, ...).
    var onGatewayTailState: ((String, [ACP.Value]) -> Void)?
    /// Set by the app: applies the events that arrived before the answer that says where the tail starts.
    var onGatewayHeldEvents: (([ACP.Value]) -> Void)?
    /// The events of a session whose tail subscribe has no answer yet. The answer carries the first `seq`, and an
    /// event can reach the app before it: until then the event would look like a gap and be dropped.
    private var gatewayHeldEvents: [String: [(seq: Int, params: ACP.Value)]] = [:]

    /// Keeps an event that came before the tail's answer. False when the session waits for no answer.
    func holdGatewayEvent(sessionId: String, seq: Int, params: ACP.Value?) -> Bool {
        guard gatewayHeldEvents[sessionId] != nil, let params else { return false }
        gatewayHeldEvents[sessionId]?.append((seq, params))
        return true
    }

    /// Hands the held events over in order, up to the first hole. The gateway sends the rest itself.
    private func releaseGatewayHeldEvents(_ id: String) {
        guard let held = gatewayHeldEvents.removeValue(forKey: id) else { return }
        var last = gatewayLastSeq(for: id)
        var next: [ACP.Value] = []
        for event in held.sorted(by: { $0.seq < $1.seq }) where event.seq == last + 1 {
            next.append(event.params)
            last = event.seq
        }
        if !next.isEmpty { onGatewayHeldEvents?(next) }
    }

    /// True when the gateway offers the tail replay.
    var supportsGatewayTail: Bool { gatewayInfo?.supports("tail") == true }

    /// The turns that come before the loaded part of a session. Added to a turn number before the gateway is asked.
    func gatewayTurnOffset(for sessionId: String) -> Int {
        gatewayTurnOffsets[sessionId] ?? 0
    }

    /// The gateway's turn number for a turn the chat shows: the chat counts from the first loaded turn, the gateway
    /// from the first turn of its log (goals plan 23.5, part D).
    func gatewayTurn(_ turn: Int, sessionId: String) -> Int {
        turn + gatewayTurnOffset(for: sessionId)
    }

    /// True while older messages of the session are not loaded yet.
    func gatewayHasEarlierHistory(_ sessionId: String) -> Bool {
        (gatewayFirstSeqs[sessionId] ?? 1) > 1
    }

    /// "Load earlier messages": the session is replayed again with a wider tail, from the start of the log. The chat
    /// is rebuilt by the replay (the reading position is not kept yet).
    func loadEarlierGatewayHistory(_ id: String) {
        guard let current = gatewayTailLoads[id], let next = GatewayTailLoad.earlier(than: current) else { return }
        gatewayTailLoads[id] = next
        gatewaySequences[id] = GatewaySequence()
        subscribeToGatewaySession(id)
    }

    /// The subscribe answered with `headSeq`: events up to it are history. Until the last of them is applied the
    /// session skips its per-event saves.
    private func gatewayReplayStarted(_ id: String, head: Int) {
        var window = gatewayReplayWindows[id] ?? GatewayReplayWindow()
        window.setHead(head)
        gatewayReplayWindows[id] = window
        if !window.isOver(lastSeq: gatewayLastSeq(for: id)) {
            sessionViewModels[id]?.isReplayingHistory = true
            ChatPerf.replayStarted(id)
        }
    }

    /// Ends the replay when the last history event has been applied. Returns true once, at that moment, after
    /// saving the chat; the caller then does its own one-time work (the session list bump).
    func gatewayReplayAppliedEvent(sessionId id: String) -> Bool {
        guard let viewModel = sessionViewModels[id], viewModel.isReplayingHistory,
              gatewayReplayWindows[id]?.isOver(lastSeq: gatewayLastSeq(for: id)) == true else { return false }
        viewModel.isReplayingHistory = false
        viewModel.saveChatState()
        return true
    }

    /// True from a subscribe until the last history event is applied, including the time before the subscribe's
    /// answer carries the head (D-131: the Server Logs skip such events' payloads).
    func isGatewayReplayPending(sessionId id: String) -> Bool {
        guard let window = gatewayReplayWindows[id] else { return false }
        return !window.isOver(lastSeq: gatewayLastSeq(for: id))
    }

    /// True while the session applies history from a replay.
    func isReplayingGatewayHistory(sessionId id: String) -> Bool {
        sessionViewModels[id]?.isReplayingHistory ?? false
    }

    /// Opens a session on the gateway by subscribing with `afterSeq` (FR-19). The first time in this run
    /// (nothing applied yet) the chat is cleared and the whole log is replayed; after that it continues
    /// from the last event applied, so a reconnect or a switch back misses nothing and repeats nothing.
    func subscribeToGatewaySession(_ id: String) {
        guard let client = gatewayClient, connectionState == .connected else {
            pendingSessionLoad = id
            return
        }
        gatewaySubscribeTicket += 1
        let ticket = gatewaySubscribeTicket
        gatewaySubscribesInFlight[id] = ticket
        let after = gatewayLastSeq(for: id)
        gatewayReplayWindows[id] = GatewayReplayWindow()
        sessionViewModels[id]?.isReplayingHistory = false
        if after == 0 {
            gatewaySequences[id] = GatewaySequence()
            currentSessionViewModel?.setChatMessages([])
            currentSessionViewModel?.resetStreamingState()
        }
        connectionManager.markSessionMaterialized(id)
        pendingSessionLoad = nil
        // A cold open loads the last turns only, when the gateway offers the tail (goals plan 23.5, part D).
        let tail: GatewayTailLoad? = (after == 0 && supportsGatewayTail)
            ? (gatewayTailLoads[id] ?? .turns(GatewayTailLoad.openTurns))
            : nil
        gatewayHeldEvents[id] = tail == nil ? nil : []
        Task { @MainActor in
            defer {
                // Clear the in-flight mark only if no later subscribe took it over.
                if gatewaySubscribesInFlight[id] == ticket { gatewaySubscribesInFlight[id] = nil }
            }
            do {
                let subscription = try await client.subscribe(sessionId: id, afterSeq: after, tailTurns: tail?.tailTurns)
                // A later subscribe for this session took over: its own answer says where the log starts.
                guard gatewaySubscribesInFlight[id] == ticket else { return }
                if tail != nil, selectedSessionId != id {
                    // Another session is on screen: nothing of this answer can be shown, so the next open is cold.
                    gatewayHeldEvents[id] = nil
                    gatewaySequences[id] = GatewaySequence()
                    gatewayReplayWindows[id] = nil
                    return
                }
                if after == 0 {
                    // Every cold open or wider reload says where its log starts. A full load answers fromSeq 1 and
                    // no turns before, which clears "Load earlier" (goals plan 23.5, part D).
                    if let tail { gatewayTailLoads[id] = tail }
                    gatewayFirstSeqs[id] = subscription.fromSeq
                    gatewayTurnOffsets[id] = subscription.turnsBefore
                    // Events start at fromSeq: the last one applied is the one before it.
                    if subscription.fromSeq > 1 {
                        gatewaySequences[id] = GatewaySequence(lastSeq: subscription.fromSeq - 1)
                    }
                    if !subscription.state.isEmpty {
                        onGatewayTailState?(id, subscription.state)
                    }
                }
                gatewayReplayStarted(id, head: subscription.headSeq)
                releaseGatewayHeldEvents(id)
            } catch {
                guard gatewaySubscribesInFlight[id] == ticket else { return }
                gatewayHeldEvents[id] = nil
                gatewayReplayWindows[id] = nil // no head will come: the Server Logs go back to full lines (D-131)
                sessionViewModels[id]?.isReplayingHistory = false
                connectionManager.markSessionUnmaterialized(id)
                currentSessionViewModel?.loadChatState(serverId: self.id, sessionId: id, canLoadFromStorage: true)
                if GatewayUnknownSession.isUnknown(error), let onGatewaySessionUnknown {
                    onGatewaySessionUnknown(id) // D-106: re-attach, or offer removal from this phone
                    return
                }
                appendClosure("Failed to open session: \((error as? GatewayError)?.message ?? error.localizedDescription)")
            }
        }
    }

    /// Set by the app: called when the gateway does not know a session this app opens (D-106).
    var onGatewaySessionUnknown: ((String) -> Void)?

    /// The ticket of the subscribe in flight for each session, set by `subscribeToGatewaySession`.
    /// Only `resubscribeGatewaySessionAfterGap` reads it, so repeated gaps send one subscribe.
    private var gatewaySubscribesInFlight: [String: Int] = [:]
    private var gatewaySubscribeTicket = 0

    /// Subscribes again after a gap in `seq`, unless a subscribe for the session is already in flight.
    /// A gap while that subscribe is pending would send the same request again and again.
    func resubscribeGatewaySessionAfterGap(_ id: String) {
        guard gatewaySubscribesInFlight[id] == nil else { return }
        subscribeToGatewaySession(id)
    }

    /// Set by the app: reloads the gateway home (projects and sessions). A gateway's session list is loaded this way.
    var onGatewayHomeRefresh: (() -> Void)?

    /// The sessions this app created that the agent has not answered for yet. They are not on the gateway yet.
    var gatewayPendingSessionIds: Set<String> { pendingLocalSessions }

    /// `session/load` through the gateway, for a session the gateway does not know (D-106, the re-attach step only).
    func loadGatewaySessionOnAgent(sessionId: String, cwd: String) async throws {
        guard connectionState == .connected, let service = getServiceClosure() else { throw GatewayError.disconnected }
        _ = try await service.loadSession(ACPSessionLoadPayload(sessionId: sessionId, workingDirectory: cwd))
    }

    /// After a reconnect the gateway has forgotten this socket's subscription: subscribe again.
    func resubscribeGatewaySessionIfNeeded() {
        guard isGatewayServer, let id = selectedSessionId, !id.isEmpty, !pendingLocalSessions.contains(id) else { return }
        subscribeToGatewaySession(id)
    }

    /// Detected protocol for this server.
    private var connectedProtocol: ACPConnectedProtocol?

    /// Cache delegates and dependencies
    weak var cacheDelegate: ACPSessionCacheDelegate?
    weak var eventDelegate: ACPSessionEventDelegate?
    weak var storage: SessionStorage?
    private let getServiceClosure: () -> ACPService?
    let appendClosure: (String) -> Void
    private let logWireClosure: (String, ACPWireMessage) -> Void

    /// Session-related caches
    private var sessionCache: String = ""
    private var sessionSummaryCache: [SessionSummary] = []
    private(set) var lastLoadedSession: String?
    private var pendingLocalSessions: Set<String> = []
    private var pendingLocalSessionCwds: [String: String] = [:]
    /// The gateway MCP set chosen for a pending session, sent with its session/new (D-107).
    private var pendingLocalSessionMCPIDs: [String: [String]] = [:]
    /// The runner a new gateway session was started with, by placeholder id. Absent: the project's own runner.
    private var pendingLocalSessionRunners: [String: String] = [:]
    /// The approval a new gateway session was given on the new-session sheet (simplify 5). Absent means "Ask me".
    private var pendingLocalSessionAutoApprove: [String: Bool] = [:]
    /// The runner a new session asked for, and the model and mode picked for it (goals plan 23.3). Kept until
    /// `session/new` answers: the answer's models and modes are remembered, and the picks are sent after it.
    private struct PendingSessionControls {
        let runnerKey: String
        let choice: RunnerControlChoice?
    }
    private var pendingLocalSessionControlState: [String: PendingSessionControls] = [:]
    /// Holds the first prompt of a session until its picked model and mode are set (FR-89), by session id.
    private var pendingControlGates: [String: SessionControlGate] = [:]
    /// How long the first prompt waits for the picked model and mode (FR-89). Tests shorten it.
    var controlDeadlineSeconds: TimeInterval = 10
    private var pendingLocalSessionNewCwds: [String: Bool] = [:]
    private var creatingSessionTasks: [String: Task<Void, Never>] = [:]
    // Note: Unlike AppViewModel which uses (serverId: UUID, sessionId: String)? tuple,
    // ServerViewModel only needs String? since it represents a single server.
    var pendingSessionLoad: String?

    /// Placeholder ID -> Resolved ID mapping (Phase 1 session isolation)
    private var resolvedSessionIds: [String: String] = [:]

    /// Connection-related state
    private var pendingRequests: [ACP.ID: String] = [:]
    private var pendingNewSessionCwd: String?
    /// Text for the composer of the next session this view model creates (the builder's first message). It is
    /// placed in the draft once, and never sent.
    var pendingFirstDraft: PendingBuilderMessage?
    private var pendingNewSessionPlaceholderId: String?
    private var pendingMultiCwdFetch: (remaining: Int, sessions: [SessionSummary])?

    private func startupLog(_ message: String) {
        print("[APP][STARTUP] \(message)")
    }

    // MARK: - Initialization

    init(
        id: UUID,
        name: String,
        scheme: String,
        host: String,
        token: String,
        cfAccessClientId: String = "",
        cfAccessClientSecret: String = "",
        workingDirectory: String = "/",
        connectionManager: ACPClientManager,
        getService: @escaping () -> ACPService?,
        append: @escaping (String) -> Void,
        logWire: @escaping (String, ACPWireMessage) -> Void,
        cacheDelegate: ACPSessionCacheDelegate? = nil,
        storage: SessionStorage? = nil
    ) {
        self.id = id
        self.name = name
        self.scheme = scheme
        self.host = host
        self.token = token
        self.cfAccessClientId = cfAccessClientId
        self.cfAccessClientSecret = cfAccessClientSecret
        self.workingDirectory = workingDirectory
        self.connectionManager = connectionManager
        self.getServiceClosure = getService
        self.appendClosure = append
        self.logWireClosure = logWire
        self.cacheDelegate = cacheDelegate
        self.eventDelegate = self  // ServerViewModel now implements ACPSessionEventDelegate
        self.storage = storage
    }

    // MARK: - Session ViewModel Management (from Phase 1)

    /// Creates a new SessionViewModel instance for the given session ID.
    private func createSessionViewModel(for sessionId: String) -> ACPSessionViewModel {
        let viewModel = ACPSessionViewModel(
            dependencies: .init(
                getService: getServiceClosure,
                append: appendClosure,
                logWire: logWireClosure
            )
        )

        // Set delegates
        viewModel.cacheDelegate = cacheDelegate
        viewModel.eventDelegate = eventDelegate

        // Set image attachment support based on agent capabilities
        let supportsImages = agentInfo?.capabilities.promptCapabilities.image ?? false
        viewModel.setSupportsImageAttachment(supportsImages)

        return viewModel
    }

    /// Migrates a session view model from placeholder ID to resolved ID.
    func migrateSessionViewModel(from placeholderId: String, to resolvedId: String) {
        guard placeholderId != resolvedId else { return }

        if let viewModel = sessionViewModels.removeValue(forKey: placeholderId) {
            sessionViewModels[resolvedId] = viewModel
            viewModel.setSessionContext(serverId: id, sessionId: resolvedId)
        }
    }

    /// Removes a session view model.
    func removeSessionViewModel(for sessionId: String) {
        sessionViewModels.removeValue(forKey: sessionId)
    }

    /// Removes all session view models for this server.
    func removeAllSessionViewModels() {
        sessionViewModels.removeAll()
    }

    // MARK: - Session Helper Methods

    /// Check if this server supports session/load capability.
    private func canLoadSession() -> Bool {
        // Default to true - try server load first (will fail gracefully if not supported)
        // We can't default to false because agentInfo might not be set yet on startup
        isGatewayServer || (agentInfo?.capabilities.loadSession ?? true)
    }

    /// Check if this server supports session/resume capability.
    private func canResumeSession() -> Bool {
        agentInfo?.capabilities.resumeSession ?? false
    }

    /// Check if there are cached messages for a session.
    func hasCachedMessages(sessionId: String) -> Bool {
        return cacheDelegate?.loadMessages(for: id, sessionId: sessionId)?.isEmpty == false
    }

    /// Resolve effective working directory for this server.
    private func effectiveWorkingDirectory(endpointURL: URL, configuredWorkingDirectory: String) -> String {
        configuredWorkingDirectory
    }

    /// Resolve effective working directory for this server.
    private func effectiveWorkingDirectory(_ configuredWorkingDirectory: String) -> String {
        guard let endpointURL = URL(string: endpointURLString) else { return configuredWorkingDirectory }
        return effectiveWorkingDirectory(endpointURL: endpointURL, configuredWorkingDirectory: configuredWorkingDirectory)
    }

    /// Redact working directory for storage (don't store review endpoint paths).
    private func redactedWorkingDirectoryForStorage(_ cwd: String?) -> String? {
        cwd
    }

    /// Sanitize working directory input.
    private func sanitizeWorkingDirectory(_ value: String) -> String {
        let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? "/" : trimmed
    }

    /// Resolved working directory for this server.
    private var resolvedWorkingDirectory: String {
        let sanitized = sanitizeWorkingDirectory(workingDirectory)
        guard let endpointURL = URL(string: endpointURLString) else { return sanitized }
        return effectiveWorkingDirectory(endpointURL: endpointURL, configuredWorkingDirectory: sanitized)
    }

    /// Remember a working directory as recently used.
    /// Returns true if this is a new working directory that was just added.
    @discardableResult
    private func rememberUsedWorkingDirectory(_ cwd: String) -> Bool {
        let trimmed = cwd.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return false }
        return storage?.addUsedWorkingDirectory(trimmed, forServerId: id) ?? false
    }

    /// Re-fetch sessions if a new working directory was added and the agent supports session listing.
    private func refetchSessionsIfNeeded(newCwdAdded: Bool) {
        guard newCwdAdded else { return }
        guard let agentInfo = agentInfo, agentInfo.capabilities.listSessions else { return }
        guard connectionState == .connected else { return }

        appendClosure("New working directory detected; re-fetching sessions from all directories")
        fetchSessionList(force: true)
    }

    /// Remember session in cache and storage.
    /// Returns true if a new working directory was added.
    @discardableResult
    private func rememberSession(_ sessionId: String, cwd: String? = nil) -> Bool {
        guard !sessionId.isEmpty else { return false }
        sessionCache = sessionId
        let configuredCwd = cwd ?? resolvedWorkingDirectory
        let sessionCwd = effectiveWorkingDirectory(configuredCwd)
        let storedCwd = redactedWorkingDirectoryForStorage(sessionCwd)
        let now = Date()

        // Track timestamp and title from existing session (if any)
        let existingSession = sessionSummaries.first(where: { $0.id == sessionId })
        let timestamp = existingSession?.updatedAt ?? now
        let title = existingSession?.title

        if let index = sessionSummaries.firstIndex(where: { $0.id == sessionId }) {
            // Update existing session's CWD if we have a more specific one
            let existing = sessionSummaries[index]
            if cwd != nil && existing.cwd != storedCwd {
                sessionSummaries[index] = SessionSummary(
                    id: existing.id,
                    title: existing.title,
                    cwd: storedCwd,
                    updatedAt: existing.updatedAt
                )
                setSessionSummaries(sessionSummaries) // Trigger UI update
            }
        } else {
            // Insert at the beginning with current timestamp so newest sessions appear first
            sessionSummaries.insert(SessionSummary(id: sessionId, title: nil, cwd: storedCwd, updatedAt: now), at: 0)
            setSessionSummaries(sessionSummaries) // Trigger UI update
        }

        // Never persist local-only draft sessions.
        guard !pendingLocalSessions.contains(sessionId) else { return false }

        // Persist to Core Data - preserve existing timestamp if updating
        let sessionInfo = StoredSessionInfo(sessionId: sessionId, title: title, cwd: storedCwd, updatedAt: timestamp)
        storage?.saveSession(sessionInfo, forServerId: id)
        return rememberUsedWorkingDirectory(sessionCwd)
    }

    // MARK: - Session List Management

    /// Check if this server supports session/list capability.
    private func sessionListSupportFlag() -> Bool? {
        agentInfo?.capabilities.listSessions
    }

    /// Check if session list can be fetched.
    private func canFetchSessionList(force: Bool = false) -> Bool {
        // Default to true - try server first, fall back to cache if it fails
        // The response handler will gracefully handle failures
        sessionListSupportFlag() ?? true
    }

    /// Sort session summaries by timestamp.
    private func sortSessionSummaries(_ summaries: [SessionSummary]) -> [SessionSummary] {
        var bestById: [String: SessionSummary] = [:]
        bestById.reserveCapacity(summaries.count)

        for summary in summaries {
            if let existing = bestById[summary.id] {
                switch (existing.updatedAt, summary.updatedAt) {
                case let (existingDate?, newDate?):
                    if newDate > existingDate {
                        bestById[summary.id] = summary
                    }
                case (nil, _?):
                    bestById[summary.id] = summary
                default:
                    break
                }
            } else {
                bestById[summary.id] = summary
            }
        }

        return bestById.values.sorted { lhs, rhs in
            switch (lhs.updatedAt, rhs.updatedAt) {
            case let (lDate?, rDate?):
                return lDate > rDate
            case (_?, nil):
                return true
            case (nil, _?):
                return false
            default:
                return lhs.id < rhs.id
            }
        }
    }

    /// Set session summaries for this server.
    private func setSessionSummaries(_ summaries: [SessionSummary]) {
        let sorted = sortSessionSummaries(summaries)
        sessionSummaries = sorted
        sessionSummaryCache = sorted
    }

    /// Load cached sessions for this server.
    func loadCachedSessions() {
        if !sessionSummaryCache.isEmpty {
            sessionSummaries = sessionSummaryCache
        } else if let storage = storage {
            // Try to load from Core Data first (persistent cache)
            let storedSessions = storage.fetchSessions(forServerId: id)
            if !storedSessions.isEmpty {
                let summaries = storedSessions.map { $0.toSessionSummary() }
                sessionSummaries = summaries
                appendClosure("Loaded \(storedSessions.count) persisted session(s) from storage")
            } else if !sessionCache.isEmpty {
                // Only fall back to single sessionCache if storage is also empty
                sessionSummaries = [SessionSummary(id: sessionCache, title: nil)]
            } else {
                sessionSummaries = []
            }
        } else if !sessionCache.isEmpty {
            // No storage available, use sessionCache as last resort
            sessionSummaries = [SessionSummary(id: sessionCache, title: nil)]
        } else {
            sessionSummaries = []
        }
    }

    /// Persist sessions to storage.
    private func persistSessionsToStorage() {
        let sessions = sessionSummaries.filter { !pendingLocalSessions.contains($0.id) }
        guard !sessions.isEmpty || sessionListSupportFlag() == true else { return }

        for session in sessions {
            let storedInfo = StoredSessionInfo(
                sessionId: session.id,
                title: session.title,
                cwd: session.cwd,
                updatedAt: session.updatedAt
            )
            storage?.saveSession(storedInfo, forServerId: id)
        }

        // For agents that support `session/list`, prune stale cache entries
        if sessionListSupportFlag() == true {
            let keep = Set(sessions.map(\.id))
            _ = storage?.pruneSessions(forServerId: id, keeping: keep)
        }
    }

    /// Update session timestamp.
    private func bumpSessionTimestamp(sessionId: String, cwd: String? = nil, timestamp: Date = Date()) {
        let configuredCwd = sessionSummaries.first(where: { $0.id == sessionId })?.cwd ?? cwd ?? resolvedWorkingDirectory
        let resolvedCwd = effectiveWorkingDirectory(configuredCwd)
        let storedCwd = redactedWorkingDirectoryForStorage(resolvedCwd)

        if let index = sessionSummaries.firstIndex(where: { $0.id == sessionId }) {
            let existing = sessionSummaries[index]
            let updated = SessionSummary(id: existing.id, title: existing.title, cwd: existing.cwd ?? storedCwd, updatedAt: timestamp)
            sessionSummaries.remove(at: index)
            sessionSummaries.insert(updated, at: 0)
        } else {
            sessionSummaries.insert(SessionSummary(id: sessionId, title: nil, cwd: storedCwd, updatedAt: timestamp), at: 0)
        }

        setSessionSummaries(sessionSummaries)

        // Only persist local timestamps for servers that lack session/list
        let touchLocalTimestamp = (sessionListSupportFlag() == false)
        storage?.updateSession(sessionId: sessionId, forServerId: id, title: nil, touchUpdatedAt: touchLocalTimestamp)
    }

    /// Update session title from first prompt.
    private func updateSessionTitleIfNeeded(with text: String) {
        guard !sessionId.isEmpty else { return }
        guard let index = sessionSummaries.firstIndex(where: { $0.id == sessionId }),
              sessionSummaries[index].title == nil else { return }

        guard let title = SessionTitle.fromFirstPrompt(text) else { return }

        let existingSession = sessionSummaries[index]
        sessionSummaries[index] = SessionSummary(id: sessionId, title: title, cwd: existingSession.cwd, updatedAt: existingSession.updatedAt)
        setSessionSummaries(sessionSummaries)

        let touchLocalTimestamp = (sessionListSupportFlag() == false)
        storage?.updateSession(sessionId: sessionId, forServerId: id, title: title, touchUpdatedAt: touchLocalTimestamp)
    }

    /// Fail a pending turn with an error message.
    private func failPendingTurn(_ message: String) {
        currentSessionViewModel?.abandonStreamingMessage()
        currentSessionViewModel?.addSystemErrorMessage(message)
    }

    /// Format prompt error for display.
    private func formatPromptError(_ error: Error) -> String {
        ACPAgentErrorText.text(for: error)
    }

    /// Sets the picked model and mode on the new session, in that order, before its first prompt (FR-89). A value the
    /// session does not offer is not sent. A refusal is shown in the session as a notice and does not stop it. The
    /// gate opens when the calls have answered or failed; `sendPrompt` waits on it for at most `controlDeadlineSeconds`.
    private func applyPickedControls(_ choice: RunnerControlChoice, offered: RunnerControlMemory.Offer?, sessionId: String) {
        let calls = RunnerControlPlan.calls(choice, offered: offered)
        // The new session's own view model: the person may open another session before the calls answer.
        let session = currentSessionViewModel
        for notice in calls.notices {
            session?.addSystemMessage(notice)
        }
        let gate = SessionControlGate()
        pendingControlGates[sessionId] = gate
        guard let service else {
            gate.open()
            return
        }
        Task { @MainActor [weak self] in
            defer { gate.open() }
            if let modelCall = calls.model {
                await self?.setPickedModel(modelCall, offered: offered, sessionId: sessionId, session: session, service: service)
            }
            if let modeId = calls.mode {
                do {
                    _ = try await service.setSessionMode(ACPSessionSetModePayload(sessionId: sessionId, modeId: modeId))
                    session?.showPickedMode(modeId, serverId: self?.id, sessionId: sessionId)
                } catch {
                    session?.addSystemMessage("The mode \(modeId) wasn't set. The session uses the default.")
                }
            }
        }
    }

    /// Sets the model through the model config option when the runner has one (D-112), else `session/set_model`.
    private func setPickedModel(
        _ call: RunnerControlPlan.Calls.ModelCall,
        offered: RunnerControlMemory.Offer?,
        sessionId: String,
        session: ACPSessionViewModel?,
        service: ACPService
    ) async {
        switch call {
        case .model(let modelId):
            do {
                _ = try await service.setSessionModel(ACPSessionSetModelPayload(sessionId: sessionId, modelId: modelId))
                session?.applySessionModels(
                    ACPSessionModelInfo(availableModels: offered?.models?.availableModels ?? [], currentModelId: modelId),
                    serverId: id, sessionId: sessionId
                )
                SessionControlStore.update(serverId: id, sessionId: sessionId) {
                    SessionControlPatch.setModel(modelId, in: &$0)
                }
            } catch {
                session?.addSystemMessage("The model \(modelId) wasn't set. The session uses the default.")
            }
        case .configOption(let configId, let value):
            do {
                _ = try await service.setSessionConfigOption(
                    ACPSessionSetConfigOptionPayload(sessionId: sessionId, configId: configId, value: .string(value))
                )
                session?.showPickedConfigValue(.string(value), configId: configId, serverId: id, sessionId: sessionId)
            } catch {
                session?.addSystemMessage("The model \(value) wasn't set. The session uses the default.")
            }
        }
    }

    /// Finalize pending session creation after session/new response.
    private func finalizePendingSessionCreation(response: ACP.AnyResponse, placeholderId: String, fallbackCwd: String) {
        // Guard against duplicate finalization
        let isPending = pendingLocalSessions.contains(placeholderId)
        guard isPending else {
            return
        }

        pendingLocalSessionCwds.removeValue(forKey: placeholderId)

        // Parse session/new response
        let parsed = ACPSessionResponseParser.parseSessionNew(
            result: response.resultValue,
            fallbackCwd: pendingNewSessionCwd ?? fallbackCwd
        )
        // The controls of this answer are kept on the device, so a relaunch can show them (fix 1).
        if let parsed, !parsed.sessionId.isEmpty {
            SessionControlStore.save(response.resultValue, serverId: id, sessionId: parsed.sessionId)
        }
        // The runner's models and modes are remembered for the next new-session sheet (goals plan 23.3).
        let controlState = pendingLocalSessionControlState.removeValue(forKey: placeholderId)
        let runnerKey = controlState?.runnerKey ?? ""
        RunnerControlMemory.save(response.resultValue, serverId: id, runnerId: runnerKey)

        // Extract session ID from response
        let resolvedId: String
        if let serverSessionId = parsed?.sessionId, !serverSessionId.isEmpty {
            resolvedId = serverSessionId
        } else {
            // Fallback extraction
            let directSessionId = response.resultValue?.objectValue?["sessionId"]?.stringValue
                ?? response.resultValue?.objectValue?["session"]?.stringValue
                ?? response.resultValue?.objectValue?["id"]?.stringValue

            if let directId = directSessionId, !directId.isEmpty {
                resolvedId = directId
            } else {
                resolvedId = placeholderId
            }
        }

        let resolvedCwd = parsed?.cwd ?? fallbackCwd
        let modesInfo = parsed?.modes

        // Check if this session introduced a new working directory before removing it from pending
        let newCwdAdded = pendingLocalSessionNewCwds[placeholderId] ?? false

        pendingLocalSessions.remove(placeholderId)
        pendingFirstMessages.removeValue(forKey: placeholderId)
        pendingNewSessionCwd = nil
        pendingNewSessionPlaceholderId = nil

        // Record placeholder → resolved ID mapping
        if resolvedId != placeholderId {
            if resolvedSessionIds[placeholderId] == nil {
                resolvedSessionIds[placeholderId] = resolvedId
            }
        }

        // Migrate caches if ID changed
        if resolvedId != placeholderId {
            migrateSessionRuntimeState(from: placeholderId, to: resolvedId)
        }

        // A successful session/new yields a live session that can accept prompts immediately.
        connectionManager.markSessionMaterialized(resolvedId)
        lastLoadedSession = resolvedId
        setActiveSession(resolvedId, cwd: resolvedCwd, modes: modesInfo)
        // After the migration: the placeholder's view model has taken the resolved id by now.
        if parsed?.sessionId.isEmpty == false { prefillFirstDraft(sessionId: resolvedId) }
        currentSessionViewModel?.applySessionModels(parsed?.models, serverId: id, sessionId: resolvedId)
        // Config options were never applied for a session created in the app (fix 1, cause i).
        currentSessionViewModel?.applySessionConfigOptions(parsed?.configOptions ?? [], serverId: id, sessionId: resolvedId)
        currentSessionViewModel?.saveChatState()
        if let picked = controlState?.choice, !picked.isEmpty {
            applyPickedControls(picked, offered: RunnerControlMemory.offer(serverId: id, runnerId: runnerKey), sessionId: resolvedId)
        }

        if resolvedId != placeholderId {
            removePlaceholderSession(placeholderId, replacedBy: resolvedId)
        }

        // The gateway's list gives the new session its header mark and its approval menu.
        if isGatewayServer { onGatewayHomeRefresh?() }

        // Trigger session refetch if a new working directory was added during creation
        refetchSessionsIfNeeded(newCwdAdded: newCwdAdded)
    }

    /// Remove placeholder session after resolution.
    private func removePlaceholderSession(_ placeholderId: String, replacedBy resolvedId: String?) {
        let wasActivePlaceholder = (sessionId == placeholderId) || (selectedSessionId == placeholderId)

        if let resolvedId, resolvedId != placeholderId {
            // Delete placeholder session from storage if it exists (edge case protection)
            storage?.deleteSession(sessionId: placeholderId, forServerId: id)
        }

        pendingLocalSessions.remove(placeholderId)
        pendingLocalSessionCwds.removeValue(forKey: placeholderId)
        pendingLocalSessionNewCwds.removeValue(forKey: placeholderId)

        if sessionCache == placeholderId {
            sessionCache = resolvedId ?? ""
        }
        if pendingSessionLoad == placeholderId {
            pendingSessionLoad = nil
        }

        if wasActivePlaceholder, resolvedId == nil {
            sessionId = ""
            selectedSessionId = nil
        }

        sessionSummaries.removeAll { $0.id == placeholderId }
        setSessionSummaries(sessionSummaries)

        cacheDelegate?.clearCache(for: id, sessionId: placeholderId)
        currentSessionViewModel?.removeCommands(for: id, sessionId: placeholderId)
        removeSessionViewModel(for: placeholderId)
    }

    private func migrateSessionRuntimeState(from placeholderId: String, to resolvedId: String) {
        guard placeholderId != resolvedId else { return }

        cacheDelegate?.migrateCache(serverId: id, from: placeholderId, to: resolvedId)
        migrateSessionStorageState(from: placeholderId, to: resolvedId)
        migrateSessionViewModel(from: placeholderId, to: resolvedId)

        if let viewModel = sessionViewModels[resolvedId] {
            viewModel.migrateSessionCommandsCache(for: id, from: placeholderId, to: resolvedId)
            viewModel.migrateSessionModeCache(for: id, from: placeholderId, to: resolvedId)
            viewModel.migrateSessionModelCache(for: id, from: placeholderId, to: resolvedId)
        }
    }

    private func migrateSessionStorageState(from placeholderId: String, to resolvedId: String) {
        guard let storage else { return }

        if let placeholderSession = storage.fetchSessions(forServerId: id).first(where: { $0.sessionId == placeholderId }) {
            storage.saveSession(
                StoredSessionInfo(
                    sessionId: resolvedId,
                    title: placeholderSession.title,
                    cwd: placeholderSession.cwd,
                    updatedAt: placeholderSession.updatedAt
                ),
                forServerId: id
            )
        } else {
            storage.saveSession(
                StoredSessionInfo(sessionId: resolvedId, title: nil, cwd: nil, updatedAt: nil),
                forServerId: id
            )
        }

        let messages = storage.fetchMessages(forSessionId: placeholderId, serverId: id)
        if !messages.isEmpty {
            storage.saveMessages(messages, forSessionId: resolvedId, serverId: id)
        }
    }

    // MARK: - Connection Management

    // TODO: Move connection methods from AppViewModel
    // - connect()
    // - disconnect()
    // - initializeAndWait()
    // - Message handling

    // MARK: - Session Management

    /// Puts `pendingFirstDraft` into the composer of a new session, once, and only when the composer is empty.
    private func prefillFirstDraft(sessionId: String) {
        guard pendingFirstDraft != nil else { return }
        if sessionViewModels[sessionId] == nil {
            sessionViewModels[sessionId] = createSessionViewModel(for: sessionId)
        }
        guard let viewModel = sessionViewModels[sessionId] else { return }
        guard let message = BuilderDraftPrefill.place(&pendingFirstDraft, serverId: id, into: viewModel.draft) else { return }
        BuilderHandoff.bind(serverId: id, sessionId: sessionId, slug: message.slug)
    }

    /// Set the active session and load its state.
    func setActiveSession(_ id: String, cwd: String? = nil, modes: ACPModesInfo? = nil) {
        guard !id.isEmpty else { return }
        let isNew = sessionId != id
        sessionId = id
        selectedSessionId = id

        // Load chat state through currentSessionViewModel
        if isNew {
            if hasInMemorySessionState(for: id) {
                currentSessionViewModel?.setSessionContext(serverId: self.id, sessionId: id)
            } else {
                currentSessionViewModel?.loadChatState(
                    serverId: self.id,
                    sessionId: id,
                    canLoadFromStorage: true
                )
            }
        } else {
            // Just update context for existing session
            currentSessionViewModel?.setSessionContext(serverId: self.id, sessionId: id)
        }

        // Restore or update mode state
        if let modes = modes {
            availableModes = modes.availableModes
            defaultModeId = modes.currentModeId
            currentSessionViewModel?.setAvailableModes(modes.availableModes, currentModeId: modes.currentModeId)
            currentSessionViewModel?.cacheCurrentMode(serverId: self.id, sessionId: id)
        } else if let cachedMode = currentSessionViewModel?.cachedMode(for: self.id, sessionId: id) {
            currentSessionViewModel?.setCurrentModeId(cachedMode)
            currentSessionViewModel?.setAvailableModes(availableModes, currentModeId: cachedMode)
        } else if let defaultMode = defaultModeId {
            // Apply the default mode from initialize response for new sessions
            currentSessionViewModel?.setCurrentModeId(defaultMode)
            currentSessionViewModel?.setAvailableModes(availableModes, currentModeId: defaultMode)
        }
        // Note: defaultModeId is set from initialize response and applied to new sessions

        currentSessionViewModel?.restoreSessionModels(serverId: self.id, sessionId: id)
        currentSessionViewModel?.restoreStoredControls(serverId: self.id, sessionId: id)
        currentSessionViewModel?.restoreAvailableCommands(for: self.id, sessionId: id, isNew: isNew)

        if pendingLocalSessions.contains(id) {
            pendingSessionLoad = nil
        } else if canLoadSession() && connectionState != .connected {
            pendingSessionLoad = id
        } else {
            pendingSessionLoad = nil
        }

        let newCwdAdded = rememberSession(id, cwd: cwd)
        currentSessionViewModel?.saveChatState()
        if isNew {
            appendClosure("Session ID: \(id)")
        }
        refetchSessionsIfNeeded(newCwdAdded: newCwdAdded)
    }

    /// Set the default mode ID from initialize response, to be applied to new sessions.
    func setDefaultModeId(_ modeId: String?) {
        defaultModeId = modeId
    }

    /// Load a session from the server using session/load.
    func sendLoadSession(_ sessionIdToLoad: String, cwd: String? = nil) {
        guard let service = getServiceClosure() else {
            appendClosure("Not connected")
            return
        }
        guard canLoadSession() else {
            appendClosure("Agent does not support session/load; showing cached messages only")
            pendingSessionLoad = nil
            return
        }

        if isGatewayServer {
            subscribeToGatewaySession(sessionIdToLoad)
            return
        }

        // Clear messages before loading from server - the server will replay history.
        currentSessionViewModel?.followsNewestRows = true
        currentSessionViewModel?.setChatMessages([])
        currentSessionViewModel?.resetStreamingState()

        // Determine the correct CWD for this session
        let sessionCwd: String
        if let cwd, !cwd.isEmpty {
            sessionCwd = cwd
        } else if let summary = sessionSummaries.first(where: { $0.id == sessionIdToLoad }),
                  let storedCwd = summary.cwd {
            sessionCwd = storedCwd
        } else {
            sessionCwd = resolvedWorkingDirectory
        }
        let effectiveCwd = effectiveWorkingDirectory(sessionCwd)

        let payload = ACPSessionLoadPayload(
            sessionId: sessionIdToLoad,
            workingDirectory: effectiveCwd
        )

        Task { @MainActor in
            do {
                _ = try await service.loadSession(payload)
            } catch {
                if case ACPServiceError.rpc(_, let rpcError) = error, rpcError.code == -32601 {
                    if var info = agentInfo {
                        info.capabilities.loadSession = false
                        agentInfo = info
                    }
                    appendClosure("session/load disabled for this agent (Method not found)")
                }
                currentSessionViewModel?.followsNewestRows = false
                currentSessionViewModel?.loadChatState(
                    serverId: self.id,
                    sessionId: sessionIdToLoad,
                    canLoadFromStorage: true
                )
                appendClosure("Failed to load session: \(error)")
            }
        }
        pendingSessionLoad = nil
    }

    /// Open a session - if connected, use session/load to restore it from the server.
    func openSession(_ id: String) {
        // IMPORTANT: If this ID is a placeholder that has been resolved, use the resolved ID.
        // This prevents the session ID from bouncing back to the placeholder when SwiftUI
        // re-renders the view with stale navigation state.
        let resolvedId = resolvedSessionIds[id] ?? id

        if connectedProtocol == .codexAppServer {
            setActiveSession(resolvedId)
            return
        }
        // If we have cached messages for this session, just use them.
        // Only send session/load if cache is empty (e.g., fresh app launch).
        let hasCachedMessages = hasCachedMessages(sessionId: resolvedId)

        // Also check if we have locally stored messages (for agents without session/load)
        let hasStoredMessages = !(storage?.fetchMessages(forSessionId: resolvedId, serverId: self.id).isEmpty ?? true)
        let hasInMemoryState = hasInMemorySessionState(for: resolvedId)

        setActiveSession(resolvedId)

        // Draft local sessions haven't been created on the server yet.
        // Note: Check both original id and resolvedId since the placeholder may not yet be removed
        if pendingLocalSessions.contains(id) || pendingLocalSessions.contains(resolvedId) {
            pendingSessionLoad = nil
            lastLoadedSession = resolvedId
            return
        }

        if isGatewayServer {
            // Always subscribe: events of a session that was not on screen were not applied, and a
            // subscribe from the last applied event brings them in (D-028).
            lastLoadedSession = resolvedId
            if connectionState == .connected, isInitialized {
                subscribeToGatewaySession(resolvedId)
            } else {
                pendingSessionLoad = resolvedId
            }
            return
        }

        if connectionManager.isSessionMaterialized(resolvedId) {
            pendingSessionLoad = nil
            lastLoadedSession = resolvedId
            return
        }

        // If `session/resume` is supported, we reattach on-demand as part of prompt preflight.

        let hasLocalMessages = hasCachedMessages || hasStoredMessages || hasInMemoryState

        if hasLocalMessages && canLoadSession() {
            // We have locally cached messages, but the session may not be materialized
            // on the server (e.g., after app restart). Per ACP spec, session/load
            // replays the full conversation history, so we clear local messages and
            // let the server replay them.
            lastLoadedSession = resolvedId
            pendingSessionLoad = nil
            if connectionState == .connected, isInitialized {
                sendLoadSession(resolvedId)
            } else {
                pendingSessionLoad = resolvedId
            }
        } else if hasLocalMessages {
            // Agent doesn't support session/load, just show cached messages
            lastLoadedSession = resolvedId
            pendingSessionLoad = nil
        } else if canLoadSession() {
            // Need to load from server
            if connectionState == .connected, isInitialized {
                sendLoadSession(resolvedId)
            } else {
                // Not connected or not initialized yet - queue for later
                pendingSessionLoad = resolvedId
                if connectionState != .connected {
                    // TODO: Call connectInitializeAndFetchSessions() when it's moved
                }
            }
        } else {
            pendingSessionLoad = nil
        }
    }

    private func hasInMemorySessionState(for sessionId: String) -> Bool {
        guard let viewModel = sessionViewModels[sessionId] else { return false }
        return !viewModel.chatMessages.isEmpty || viewModel.currentStreamingAssistantMessageId() != nil
    }

    /// Create a new session.
    func sendNewSession(workingDirectory: String? = nil) {
        startNewSession(workingDirectory: workingDirectory, mcpEnabledIDs: nil)
    }

    /// Create a new session. `mcpEnabledIDs` is the gateway MCP set the new-session sheet chose (D-107).
    /// Nil sends no MCP key, so the gateway uses its defaults. `runner` is a runner id other than the
    /// project's own; nil (or empty) sends no runner key, so the project's runner is used. `firstMessage` is sent
    /// once when the session can take it now; else it waits in the new session's message box.
    func startNewSession(
        workingDirectory: String?,
        mcpEnabledIDs: [String]?,
        runner: String? = nil,
        autoApprove: Bool = false,
        controls: RunnerControlChoice? = nil,
        firstMessage: String? = nil
    ) {
        // FR-26: a gateway session starts in a registered project. A blank path is never sent as "/".
        if gatewayNewSessionBlocked(isGateway: isGatewayServer, selectedProjectPath: workingDirectory) {
            appendClosure("Pick a project on the gateway to start a session.")
            return
        }
        // A plain ACP connection with a blank working directory has no folder to start in: it is told so,
        // and no session/new is sent (the blank never becomes "/").
        if plainACPNewSessionBlocked(
            isGateway: isGatewayServer,
            requested: workingDirectory,
            connectionWorkingDirectory: self.workingDirectory
        ) {
            appendClosure(plainACPBlankWorkingDirectoryMessage)
            return
        }
        let sanitizedCwd = workingDirectory?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false
            ? sanitizeWorkingDirectory(workingDirectory!)
            : nil

        if connectedProtocol == .codexAppServer {
            appendClosure("Codex threads are handled by CodexServerViewModel")
            return
        }

        let pendingId = UUID().uuidString
        if let sanitizedCwd {
            pendingLocalSessionCwds[pendingId] = sanitizedCwd
            let newCwdAdded = rememberUsedWorkingDirectory(sanitizedCwd)
            pendingLocalSessionNewCwds[pendingId] = newCwdAdded
        }
        if let mcpEnabledIDs {
            pendingLocalSessionMCPIDs[pendingId] = mcpEnabledIDs
        }
        if let runner, !runner.isEmpty {
            pendingLocalSessionRunners[pendingId] = runner
        }
        pendingLocalSessionAutoApprove[pendingId] = autoApprove
        pendingLocalSessionControlState[pendingId] = PendingSessionControls(
            runnerKey: controls?.runnerId ?? (runner ?? ""),
            choice: controls
        )

        pendingLocalSessions.insert(pendingId)
        setActiveSession(pendingId, cwd: sanitizedCwd)

        // Try to create session immediately if connected and initialized
        if connectionState == .connected,
           let service = getServiceClosure(),
           isInitialized {
            pendingNewSessionPlaceholderId = pendingId

            let task = Task { @MainActor [weak self] in
                guard let self else { return }
                let configuredCwd = self.pendingLocalSessionCwds[pendingId] ?? self.resolvedWorkingDirectory
                let creationCwd = self.effectiveWorkingDirectory(configuredCwd)
                self.pendingNewSessionCwd = creationCwd
                let newCwdAdded = self.rememberUsedWorkingDirectory(creationCwd)
                // Preserve any earlier working-directory discovery from placeholder edits.
                self.pendingLocalSessionNewCwds[pendingId] = (self.pendingLocalSessionNewCwds[pendingId] == true) || newCwdAdded
                let mcpIDs = self.pendingLocalSessionMCPIDs.removeValue(forKey: pendingId)
                let runner = self.pendingLocalSessionRunners.removeValue(forKey: pendingId)
                let autoApprove = self.pendingLocalSessionAutoApprove.removeValue(forKey: pendingId) ?? false
                let payload = ACPSessionCreatePayload(
                    workingDirectory: creationCwd,
                    mcpServers: [],
                    meta: await self.gatewayCreateMeta(forCwd: creationCwd, mcpIDs: mcpIDs, runner: runner, autoApprove: autoApprove)
                )

                do {
                    let response = try await service.createSession(payload)
                    self.rememberGatewayMCPSession(response, mcpIDs: mcpIDs)
                    self.finalizePendingSessionCreation(
                        response: response,
                        placeholderId: pendingId,
                        fallbackCwd: creationCwd
                    )
                    self.appendClosure("Session created with metadata")
                } catch {
                    self.failPendingSessionCreation(
                        placeholderId: pendingId,
                        errorMessage: ACPAgentErrorText.text(for: error)
                    )
                }
                self.creatingSessionTasks.removeValue(forKey: pendingId)
            }
            creatingSessionTasks[pendingId] = task
            appendClosure("Creating new session...")
            if let firstMessage {
                // The composer's own path: it shows the message and sends it once the session exists.
                pendingFirstMessages[pendingId] = firstMessage
                sendPrompt(promptText: firstMessage, images: [])
            }
        } else {
            appendClosure("Prepared new session (will be created on first send)")
            if let firstMessage { currentSessionViewModel?.draft.text = firstMessage }
        }
    }

    /// Update the working directory for the current pending session before it is materialized.
    func updatePendingSessionWorkingDirectory(_ newValue: String) {
        guard isPendingSession else { return }

        let sanitized = sanitizeWorkingDirectory(newValue)
        pendingLocalSessionCwds[sessionId] = sanitized

        let newCwdAdded = rememberUsedWorkingDirectory(sanitized)
        pendingLocalSessionNewCwds[sessionId] = (pendingLocalSessionNewCwds[sessionId] == true) || newCwdAdded

        if let index = sessionSummaries.firstIndex(where: { $0.id == sessionId }) {
            let existing = sessionSummaries[index]
            sessionSummaries[index] = SessionSummary(
                id: existing.id,
                title: existing.title,
                cwd: sanitized,
                updatedAt: existing.updatedAt
            )
            setSessionSummaries(sessionSummaries)
        }
    }

    /// `_meta["bob/mode"]` for a new session on a gateway, from the project's default mode (FR-34).
    /// Empty when there is no gateway, no project for the path or no default. A failed lookup starts
    /// the session without a mode rather than failing it.
    func gatewayStartMeta(forCwd cwd: String) async -> [String: ACP.Value] {
        guard isGatewayServer, let client = gatewayClient else { return [:] }
        guard let projects = try? await client.projects(),
              let mode = ForkSessionAgentRules.startMode(forCwd: cwd, projects: projects) else { return [:] }
        return ["bob/mode": .string(mode)]
    }

    /// FR-36: asks the agent to delete the session when it advertised `session/delete`, then removes
    /// it from this device. If the agent refuses or the call fails, the session stays on this device.
    func deleteSessionOnAgent(_ sessionId: String) async throws {
        let isPending = pendingLocalSessions.contains(sessionId)
        guard ForkSessionAgentRules.sendsDeleteToAgent(agentInfo?.capabilities ?? AgentCapabilityState(), isPending: isPending) else {
            deleteSession(sessionId)
            return
        }
        guard connectionState == .connected, let service = getServiceClosure() else {
            throw ForkSessionDeleteError.notConnected
        }
        _ = try await service.deleteSession(ACPSessionDeletePayload(sessionId: sessionId))
        deleteSession(sessionId)
    }

    /// Delete a session.
    func deleteSession(_ sessionId: String) {
        // Cancel any in-flight session creation task
        creatingSessionTasks[sessionId]?.cancel()
        creatingSessionTasks.removeValue(forKey: sessionId)
        pendingLocalSessions.remove(sessionId)
        pendingLocalSessionCwds.removeValue(forKey: sessionId)
        pendingLocalSessionNewCwds.removeValue(forKey: sessionId)
        resolvedSessionIds.removeValue(forKey: sessionId)
        sessionSummaries.removeAll { $0.id == sessionId }
        setSessionSummaries(sessionSummaries)

        cacheDelegate?.clearCache(for: id, sessionId: sessionId)
        currentSessionViewModel?.removeCommands(for: id, sessionId: sessionId)

        if sessionCache == sessionId {
            sessionCache = ""
        }

        if self.sessionId == sessionId {
            self.sessionId = ""
            self.selectedSessionId = nil
            currentSessionViewModel?.resetChatState()
        }

        removeSessionViewModel(for: sessionId)
        storage?.deleteSession(sessionId: sessionId, forServerId: id)
    }

    /// Archive a session. ACP protocol does not support archive — this is a no-op.
    func archiveSession(_ sessionId: String) {
        // ACP protocol has no archive operation; use deleteSession for local removal.
    }

    /// The person has read the session-create failure.
    func dismissSessionCreateError() {
        sessionCreateError = nil
        unsentFirstMessage = nil
    }

    /// Abort a pending session creation and clean up placeholder UI state.
    private func failPendingSessionCreation(placeholderId: String, errorMessage: String) {
        guard pendingLocalSessions.contains(placeholderId) else { return }

        // Surface the error in the chat area if the placeholder is currently selected.
        if selectedSessionId == placeholderId {
            currentSessionViewModel?.addSystemErrorMessage("Session creation failed: \(errorMessage)")
        }

        appendClosure("Failed to create session: \(errorMessage)")
        // The placeholder is removed below, so its transcript cannot show this. The home shows it instead.
        sessionCreateError = errorMessage
        unsentFirstMessage = pendingFirstMessages.removeValue(forKey: placeholderId)

        // Reset in-flight creation bookkeeping so retries start clean.
        creatingSessionTasks[placeholderId]?.cancel()
        creatingSessionTasks.removeValue(forKey: placeholderId)
        pendingNewSessionCwd = nil
        pendingNewSessionPlaceholderId = nil

        // Remove the placeholder session and any cached state.
        removePlaceholderSession(placeholderId, replacedBy: nil)
    }

    /// Fetch session list from server.
    func fetchSessionList(force: Bool = false) {
        let canFetch = canFetchSessionList(force: force)
        startupLog(
            "ServerViewModel.fetchSessionList serverId=\(id.uuidString) force=\(force) canFetch=\(canFetch) connectionState=\(connectionState) isInitialized=\(isInitialized)"
        )
        // A gateway refuses session/list ("no project"), so it never gets one. Its home loads projects and
        // sessions through `_acpcode/projects/list` and `_acpcode/sessions/index`; the list is reloaded that way.
        if isGatewayServer {
            if connectionState == .connected {
                onGatewayHomeRefresh?()
            } else {
                loadCachedSessions()
            }
            return
        }
        guard canFetch else {
            loadCachedSessions()
            return
        }

        if connectionState == .connected, let service = getServiceClosure() {
            // Always fetch from all working directories to get complete session list
            sendSessionListForAllWorkingDirectories(service: service)
        } else {
            loadCachedSessions()
        }
    }

    /// Send session/list request.
    private func sendSessionList(service: ACPService) {
        Task { @MainActor in
            do {
                guard let payload = ACPSessionListPayload.forServerIfKnown(
                    workingDirectory: effectiveWorkingDirectory(resolvedWorkingDirectory),
                    isGateway: self.gatewayFlagIfApplied
                ) else {
                    self.startupLog("ServerViewModel.sendSessionList skipped: initialize result not applied serverId=\(self.id.uuidString)")
                    return
                }
                self.startupLog(
                    "ServerViewModel.sendSessionList serverId=\(self.id.uuidString) cwd=\(payload.workingDirectory ?? "nil")"
                )
                _ = try await service.listSessions(payload)
            } catch {
                appendClosure("Failed to fetch sessions: \(error)")
            }
        }
    }

    /// Send session/list for all working directories.
    private func sendSessionListForAllWorkingDirectories(service: ACPService) {
        // A gateway never gets session/list (fetchSessionList routes it to the gateway home).
        guard !isGatewayServer else {
            startupLog("ServerViewModel.sendSessionListForAllWorkingDirectories skipped: gateway serverId=\(id.uuidString)")
            return
        }
        // The cwd depends on the gateway flag, so no list goes out before the initialize result is applied.
        // The response handler for initialize calls fetchSessionList again once it is.
        guard hasAppliedInitializeResult else {
            startupLog("ServerViewModel.sendSessionListForAllWorkingDirectories skipped: initialize result not applied serverId=\(id.uuidString)")
            return
        }

        // Guard against duplicate fetches
        guard pendingMultiCwdFetch == nil else {
            startupLog("ServerViewModel.sendSessionListForAllWorkingDirectories already pending serverId=\(id.uuidString)")
            return
        }

        guard let storage = storage else {
            sendSessionList(service: service)
            return
        }

        // Normalize and apply review overrides before issuing requests to avoid using "/" on review hosts.
        let effectiveCwds = Array(Set(storage.fetchUsedWorkingDirectories(forServerId: id).map { cwd in
            let sanitized = sanitizeWorkingDirectory(cwd)
            return effectiveWorkingDirectory(sanitized)
        }))

        guard !effectiveCwds.isEmpty else {
            sendSessionList(service: service)
            return
        }

        startupLog(
            "ServerViewModel.sendSessionListForAllWorkingDirectories serverId=\(id.uuidString) cwds=\(effectiveCwds.joined(separator: " | "))"
        )
        appendClosure("Fetching sessions for \(effectiveCwds.count) working director\(effectiveCwds.count == 1 ? "y" : "ies")...")
        pendingMultiCwdFetch = (remaining: effectiveCwds.count, sessions: [])

        for cwd in effectiveCwds {
            Task { @MainActor [weak self] in
                guard let self else { return }
                let payload = ACPSessionListPayload.forServer(workingDirectory: cwd, isGateway: self.isGatewayServer)
                do {
                    _ = try await service.listSessions(payload)
                } catch {
                    self.appendClosure("Failed to fetch sessions for \(cwd): \(error)")
                    // Decrement counter on error so we don't block forever
                    self.decrementMultiCwdFetch()
                }
            }
        }
    }

    /// Handle session/list response in multi-CWD fetch mode.
    func handleSessionListResult(_ sessions: [SessionSummary]) {
        startupLog(
            "ServerViewModel.handleSessionListResult serverId=\(id.uuidString) sessions=\(sessions.count) pendingRemaining=\(pendingMultiCwdFetch?.remaining ?? 0)"
        )
        guard var pending = pendingMultiCwdFetch else {
            // Not in multi-CWD mode, update directly
            // Only update if server supports session/list, otherwise keep cached sessions
            if sessionListSupportFlag() == true {
                setSessionSummaries(sessions)
                persistSessionsToStorage()
                appendClosure("Fetched \(sessions.count) session\(sessions.count == 1 ? "" : "s")")
            } else {
                // Server doesn't support list - this response shouldn't have happened
                // Keep existing cached sessions and ignore this response
                appendClosure("Ignoring unexpected session/list response (server doesn't support list)")
            }
            return
        }

        // Accumulate sessions
        pending.sessions.append(contentsOf: sessions)
        pending.remaining -= 1

        if pending.remaining <= 0 {
            // All requests completed, finalize
            pendingMultiCwdFetch = nil
            // Only update if server supports session/list
            if sessionListSupportFlag() == true {
                setSessionSummaries(pending.sessions)
                persistSessionsToStorage()
                appendClosure("Fetched \(sessionSummaries.count) unique session\(sessionSummaries.count == 1 ? "" : "s") across working directories")
            } else {
                // Server doesn't support list - keep existing cached sessions
                appendClosure("Ignoring multi-CWD fetch results (server doesn't support list)")
            }
        } else {
            // More requests pending
            pendingMultiCwdFetch = pending
        }
    }

    /// Decrement multi-CWD fetch counter (called on error).
    private func decrementMultiCwdFetch() {
        guard var pending = pendingMultiCwdFetch else { return }

        pending.remaining -= 1

        if pending.remaining <= 0 {
            // All requests completed (some failed), finalize with what we have
            pendingMultiCwdFetch = nil

            // Only update if server supports session/list, otherwise keep cached sessions
            if sessionListSupportFlag() == true {
                setSessionSummaries(pending.sessions)
                persistSessionsToStorage()
                if pending.sessions.isEmpty {
                    appendClosure("Failed to fetch sessions from all working directories")
                } else {
                    appendClosure("Fetched \(sessionSummaries.count) sessions (some directories failed)")
                }
            } else {
                // Server doesn't support list - keep existing cached sessions
                appendClosure("Ignoring multi-CWD fetch errors (server doesn't support list)")
            }
        } else {
            pendingMultiCwdFetch = pending
        }
    }

    /// Send a prompt to the current session.
    /// - Parameters:
    ///   - promptText: The text of the prompt
    ///   - images: Attached images
    ///   - commandName: Optional command name (e.g., "edit")
    func sendPrompt(promptText: String, images: [ImageAttachment], commandName: String? = nil) {
        Task { @MainActor [weak self] in
            guard let self else { return }
            guard let service = getServiceClosure() else {
                appendClosure("Not connected")
                return
            }
            guard connectionState == .connected else {
                appendClosure("Not connected")
                return
            }
            guard !sessionId.isEmpty else {
                appendClosure("Create or load a session first")
                return
            }

            // End any prior streaming assistant message
            currentSessionViewModel?.abandonStreamingMessage()

            var prompt = promptText
            if let commandName {
                let prefix = "/\(commandName)"
                let trimmedPrompt = prompt.trimmingCharacters(in: .whitespacesAndNewlines)
                if trimmedPrompt.hasPrefix(prefix) {
                    // Already includes the command prefix
                } else if trimmedPrompt.isEmpty {
                    prompt = prefix
                } else {
                    prompt = "\(prefix) \(prompt)"
                }
            }

            // Don't create an empty turn
            if prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty, images.isEmpty {
                appendClosure("Cannot send empty prompt")
                failPendingTurn("Cannot send empty prompt")
                return
            }

            // Show the user's message immediately
            let chatImages = images.map { ChatImageData(from: $0) }
            currentSessionViewModel?.addUserMessage(content: prompt, images: chatImages)
            currentSessionViewModel?.startNewStreamingResponse()
            rememberLocalPromptForGatewayEcho(sessionId: sessionId, text: prompt)

            if !isInitialized {
                appendClosure("Initialize needed but not yet moved to ServerViewModel")
                failPendingTurn("Initialize needed")
                return
            }

            if connectedProtocol == .codexAppServer {
                appendClosure("Codex prompts are handled by CodexServerViewModel")
                return
            }

            // Handle pending local session creation
            if pendingLocalSessions.contains(sessionId) {
                let placeholderId = sessionId

                // Await in-flight session creation task if any
                if let creationTask = creatingSessionTasks[placeholderId] {
                    await creationTask.value

                    if let resolvedId = resolvedSessionIds[placeholderId] {
                        if sessionId != resolvedId {
                            setActiveSession(resolvedId)
                        }
                        resolvedSessionIds.removeValue(forKey: placeholderId)
                    }
                }

                // If still pending, create it now
                if pendingLocalSessions.contains(sessionId) {
                    let configuredCwd = pendingLocalSessionCwds[placeholderId] ?? resolvedWorkingDirectory
                    let creationCwd = effectiveWorkingDirectory(configuredCwd)
                    pendingNewSessionCwd = creationCwd
                    pendingNewSessionPlaceholderId = placeholderId
                    let newCwdAdded = rememberUsedWorkingDirectory(creationCwd)
                    // Update the flag - use OR to preserve any previous true value
                    pendingLocalSessionNewCwds[placeholderId] = (pendingLocalSessionNewCwds[placeholderId] == true) || newCwdAdded

                    let mcpIDs = pendingLocalSessionMCPIDs.removeValue(forKey: placeholderId)
                    let runner = pendingLocalSessionRunners.removeValue(forKey: placeholderId)
                    let autoApprove = pendingLocalSessionAutoApprove.removeValue(forKey: placeholderId) ?? false
                    let payload = ACPSessionCreatePayload(
                        workingDirectory: creationCwd,
                        mcpServers: [],
                        meta: await gatewayCreateMeta(forCwd: creationCwd, mcpIDs: mcpIDs, runner: runner, autoApprove: autoApprove)
                    )

                    do {
                        let response = try await service.createSession(payload)
                        rememberGatewayMCPSession(response, mcpIDs: mcpIDs)
                        finalizePendingSessionCreation(
                            response: response,
                            placeholderId: placeholderId,
                            fallbackCwd: creationCwd
                        )

                        if let resolvedId = resolvedSessionIds[placeholderId] {
                            if sessionId != resolvedId {
                                setActiveSession(resolvedId)
                            }
                            resolvedSessionIds.removeValue(forKey: placeholderId)
                        }
                    } catch {
                        failPendingSessionCreation(
                            placeholderId: placeholderId,
                            errorMessage: ACPAgentErrorText.text(for: error)
                        )
                        failPendingTurn("Failed to create session: \(ACPAgentErrorText.text(for: error))")
                        return
                    }

                    guard !sessionId.isEmpty else {
                        appendClosure("Create or load a session first")
                        failPendingTurn("Create or load a session first")
                        return
                    }
                }
            }

            if pendingLocalSessions.contains(sessionId) {
                appendClosure("Session creation still pending; aborting prompt")
                failPendingTurn("Session creation failed")
                return
            }

            guard !sessionId.isEmpty else {
                appendClosure("Create or load a session first")
                failPendingTurn("Create or load a session first")
                return
            }

            // The picks from the new-session sheet are set before the first prompt (FR-89).
            if let gate = pendingControlGates.removeValue(forKey: sessionId) {
                await gate.wait(seconds: controlDeadlineSeconds)
            }

            // Handle session re-materialization if needed
            // Try session/load first (for agents that support it), then session/resume
            // A gateway opens the session itself when a prompt needs it (D-032): the app sends no load.
            if !isGatewayServer,
               canLoadSession(),
               !pendingLocalSessions.contains(sessionId),
               !connectionManager.isSessionMaterialized(sessionId) {
                let sessionToLoad = sessionId
                let configuredCwd = sessionSummaries.first(where: { $0.id == sessionToLoad })?.cwd ?? resolvedWorkingDirectory
                let loadCwd = effectiveWorkingDirectory(configuredCwd)

                let payload = ACPSessionLoadPayload(
                    sessionId: sessionToLoad,
                    workingDirectory: loadCwd
                )

                do {
                    _ = try await service.loadSession(payload)
                    connectionManager.markSessionMaterialized(sessionToLoad)
                } catch {
                    if case ACPServiceError.rpc(_, let rpcError) = error, rpcError.code == -32601 {
                        if var info = agentInfo {
                            info.capabilities.loadSession = false
                            agentInfo = info
                        }
                        appendClosure("session/load disabled for this agent (Method not found)")
                    } else {
                        appendClosure("Failed to load session before prompt: \(error)")
                        failPendingTurn("Failed to load session: \(ACPAgentErrorText.text(for: error))")
                        return
                    }
                }
            }

            if !isGatewayServer,
               canLoadSession() == false,
               canResumeSession(),
               !pendingLocalSessions.contains(sessionId),
               !connectionManager.isSessionMaterialized(sessionId),
               !connectionManager.isResumingSession(sessionId) {
                let sessionToResume = sessionId
                let configuredCwd = sessionSummaries.first(where: { $0.id == sessionToResume })?.cwd ?? resolvedWorkingDirectory
                let resumeCwd = effectiveWorkingDirectory(configuredCwd)

                connectionManager.setResumingSession(sessionToResume, isResuming: true)
                defer { connectionManager.setResumingSession(sessionToResume, isResuming: false) }

                do {
                    let payload = ACPSessionResumePayload(
                        sessionId: sessionToResume,
                        workingDirectory: resumeCwd,
                        mcpServers: []
                    )
                    _ = try await service.resumeSession(payload)
                    connectionManager.markSessionMaterialized(sessionToResume)
                } catch {
                    if case ACPServiceError.rpc(_, let rpcError) = error, rpcError.code == -32601 {
                        if var info = agentInfo {
                            info.capabilities.resumeSession = false
                            agentInfo = info
                        }
                        appendClosure("session/resume disabled for this agent (Method not found)")
                    } else {
                        appendClosure("Failed to resume session: \(error)")
                    }
                    failPendingTurn("Failed to resume session: \(ACPAgentErrorText.text(for: error))")
                    return
                }

                guard !sessionId.isEmpty else {
                    appendClosure("Create or load a session first")
                    failPendingTurn("Create or load a session first")
                    return
                }
            }

            bumpSessionTimestamp(sessionId: sessionId)
            updateSessionTitleIfNeeded(with: prompt)

            // Log image attachment info
            if !images.isEmpty {
                appendClosure("Sending \(images.count) image(s): \(images.map { "\($0.mimeType) (\($0.sizeDescription))" }.joined(separator: ", "))")
            }

            // Build prompt content
            let imageInputs = images.map { ACPImageInput(mimeType: $0.mimeType, base64Data: $0.base64Data) }
            let promptCapabilities = agentInfo?.capabilities.promptCapabilities
            let buildResult = ACPPromptBuilder.build(
                text: prompt,
                images: imageInputs,
                capabilities: promptCapabilities
            )

            // Log warnings
            for warning in buildResult.warnings {
                appendClosure("Warning: \(warning)")
            }

            appendClosure("Prompt content blocks: \(buildResult.debugSummary)")

            // Validate prompt
            if let validationError = ACPPromptBuilder.validate(buildResult) {
                appendClosure(validationError)
                failPendingTurn(validationError)
                return
            }

            guard let payload = buildResult.makePayload(sessionId: sessionId) else {
                appendClosure("Cannot send empty prompt")
                failPendingTurn("Cannot send empty prompt")
                return
            }

            do {
                _ = try await service.sendPrompt(payload)
            } catch {
                appendClosure("Failed to send prompt: \(error)")
                let errorMessage = formatPromptError(error)
                failPendingTurn(errorMessage)
            }
        }
    }
}

// MARK: - ACPSessionEventDelegate

extension ServerViewModel: ACPSessionEventDelegate {
    func sessionModeDidChange(_ modeId: String, serverId: UUID, sessionId: String) {
        // Log mode change for user visibility
        appendClosure("Mode changed to: \(modeId)")
    }

    func sessionDidReceiveStopReason(_ reason: String, serverId: UUID, sessionId: String) {
        // Log stop reason for user visibility
        appendClosure("Prompt stopReason: \(reason)")
        guard reason == "end_turn" else { return }
        Task { @MainActor in
            await ApprovalLocalNotifier.shared.sessionCompleted(
                sessionId: sessionId,
                serverId: serverId,
                projectName: name,
                appIsActive: ApprovalLocalNotifier.appIsActive
            )
        }
    }

    func sessionLoadDidComplete(serverId: UUID, sessionId: String) {
        // Track that this session was successfully loaded
        connectionManager.markSessionMaterialized(sessionId)
        lastLoadedSession = sessionId
    }
}

/// Why a delete on the agent did not happen (FR-36).
enum ForkSessionDeleteError: LocalizedError {
    case notConnected

    var errorDescription: String? {
        switch self {
        case .notConnected: return "Not connected. The session was not deleted; try again when the server is connected."
        }
    }
}
