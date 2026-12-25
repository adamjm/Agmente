import Foundation
import Network
import ACP

/// Delegate protocol for ACPClientManager events.
@MainActor
public protocol ACPClientManagerDelegate: AnyObject {
    /// Called when the connection state changes.
    func clientManager(_ manager: ACPClientManager, didChangeState state: ACPConnectionState)
    /// Called when network availability changes.
    func clientManager(_ manager: ACPClientManager, didChangeNetworkAvailability available: Bool)
    /// Called when a connection error occurs.
    func clientManager(_ manager: ACPClientManager, didEncounterError error: Error)
    /// Called to provide log messages for debugging.
    func clientManager(_ manager: ACPClientManager, didLog message: String)
    /// Called when the service is ready for use (connected).
    func clientManager(_ manager: ACPClientManager, didCreateService service: ACPService)
    /// Called when an ACP message is received.
    func clientManager(_ manager: ACPClientManager, didReceiveMessage message: ACPWireMessage)
    /// Called when a JSON-RPC notification is received.
    func clientManager(_ manager: ACPClientManager, didReceiveNotification notification: ACP.AnyMessage)
    /// Called before an ACP request is sent.
    func clientManager(_ manager: ACPClientManager, willSendRequest request: ACP.AnyRequest)
}

/// Default implementations for optional delegate methods.
public extension ACPClientManagerDelegate {
    func clientManager(_ manager: ACPClientManager, didReceiveMessage message: ACPWireMessage) {}
    func clientManager(_ manager: ACPClientManager, didReceiveNotification notification: ACP.AnyMessage) {}
    func clientManager(_ manager: ACPClientManager, willSendRequest request: ACP.AnyRequest) {}
}

/// Configuration for establishing a connection.
public struct ACPConnectionConfig: Sendable {
    public let endpoint: URL
    public let authToken: String?
    public let cloudflareAccessClientId: String?
    public let cloudflareAccessClientSecret: String?
    public let requiresUnescapedSlashes: Bool
    public let pingInterval: TimeInterval
    /// TLS pins and client identity for this endpoint (FR-13, FR-14).
    public let tls: TransportTLSOptions

    public init(
        endpoint: URL,
        authToken: String? = nil,
        cloudflareAccessClientId: String? = nil,
        cloudflareAccessClientSecret: String? = nil,
        requiresUnescapedSlashes: Bool = false,
        pingInterval: TimeInterval = 15,
        tls: TransportTLSOptions = TransportTLSOptions()
    ) {
        self.tls = tls
        self.endpoint = endpoint
        self.authToken = authToken
        self.cloudflareAccessClientId = cloudflareAccessClientId
        self.cloudflareAccessClientSecret = cloudflareAccessClientSecret
        self.requiresUnescapedSlashes = requiresUnescapedSlashes
        self.pingInterval = pingInterval
    }
}

/// Manages ACPClient/ACPService lifecycle, reconnection, and network monitoring.
///
/// This class encapsulates all connection management logic:
/// - Connect/disconnect lifecycle
/// - Automatic reconnection with exponential backoff
/// - Network reachability monitoring
/// - Connection health checks
/// - Persistent client ID for session resumption
@MainActor
public final class ACPClientManager: ObservableObject {

    // MARK: - Published State

    @Published public private(set) var connectionState: ACPConnectionState = .disconnected
    @Published public private(set) var isConnecting: Bool = false
    @Published public private(set) var isNetworkAvailable: Bool = true
    @Published public private(set) var lastConnectedAt: Date?
    @Published public private(set) var isInitialized: Bool = false
    @Published public private(set) var isInitializing: Bool = false

    // MARK: - Configuration

    /// Maximum number of automatic reconnection attempts in one outage. The default is 3, which the tests rely on.
    /// The app passes `keepTryingReconnects` at construction (FR-92). The count starts again when the network
    /// returns or the app comes to the foreground (`resumeConnectionIfNeeded`).
    public var maxReconnectAttempts: Int = 3

    /// Attempt limit for a phone that must keep trying while it is active: waits are at most `ReconnectPolicy.maxDelay`.
    public static let keepTryingReconnects = Int.max

    /// Waits before a retry. Tests replace it with a fake clock; the default really waits.
    public var reconnectSleep: @Sendable (TimeInterval) async -> Void = { seconds in
        try? await Task.sleep(nanoseconds: UInt64(max(seconds, 0) * 1_000_000_000))
    }

    /// The random part of the retry wait, from 0 to 1. Tests fix it.
    public var reconnectJitter: @Sendable () -> Double = { Double.random(in: 0...1) }

    /// Base delay between reconnection attempts (doubles with each attempt, up to `ReconnectPolicy.maxDelay`).
    public var reconnectBaseDelay: TimeInterval = 1.0

    /// True while the app is in the foreground. Automatic reconnection waits while it is false. The app sets it
    /// from its scene phase.
    public static var isAppActive: Bool = true

    /// Timeout for health check pings.
    public var healthCheckTimeout: TimeInterval = 8.0
    /// How long a connect, or the initialize after it, may take before the attempt fails.
    /// Past it the state becomes `.failed(UnreachableEndpointError)` and the spinner stops.
    public var connectDeadline: TimeInterval = 15.0
    /// Whether to automatically send initialize after connecting.
    public var shouldAutoInitialize: Bool = false
    /// Supplies the initialization payload for auto-initialize flows.
    public var initializationPayloadProvider: (() -> ACPInitializationPayload?)?

    // MARK: - Properties

    /// The active service instance, or nil if disconnected.
    public private(set) var service: ACPService?

    public weak var delegate: ACPClientManagerDelegate?

    // MARK: - Private State

    private var shouldAutoReconnect: Bool = false
    /// Checks each endpoint before any connection attempt. Return an error to refuse it (FR-11).
    /// Set by the app, which knows the build type and each server's "Local only" setting.
    public var endpointPolicy: ((URL) -> Error?)?
    private var userInitiatedDisconnect: Bool = false
    private var reconnectTask: Task<Void, Never>?
    /// Counts the retry timers made. A timer whose number is no longer current does nothing.
    private var reconnectGeneration = 0
    private var reconnectAttempts: Int = 0
    private var connectContinuation: CheckedContinuation<Bool, Never>?
    private var initializeContinuation: CheckedContinuation<Bool, Never>?
    private var currentConfig: ACPConnectionConfig?
    private var materializedSessions = Set<String>()
    private var resumingSessions = Set<String>()
    private var lastInitializationError: Error?
    /// The service whose attempt ran past `connectDeadline`. Its late replies are ignored.
    private weak var expiredService: ACPService?

    private var pathMonitor: NetworkPathMonitoring?
    /// When the current connection was made, so a connection that lasted `ReconnectPolicy.stableAfter` resets the wait.
    private var connectedSince: Date?
    private let defaults: UserDefaults
    private let serviceFactory: ((ACPClientConfiguration, JSONEncoder) -> ACPService)?
    private let lastConnectedAtKey = "ACPClientManager.lastConnectedAt"

    // MARK: - Errors

    public struct NetworkOfflineError: LocalizedError, Sendable {
        public var errorDescription: String? { "The Internet connection appears to be offline." }
        public init() {}
    }

    /// The connect or initialize did not finish within `connectDeadline`.
    public struct UnreachableEndpointError: LocalizedError, Sendable {
        public let host: String
        public var errorDescription: String? {
            "Could not reach the gateway at \(host). Check the network, then try again."
        }
        public init(host: String) { self.host = host }
    }

    // MARK: - Initialization

    public init(
        defaults: UserDefaults = .standard,
        shouldStartNetworkMonitoring: Bool = true,
        serviceFactory: ((ACPClientConfiguration, JSONEncoder) -> ACPService)? = nil,
        pathMonitor: NetworkPathMonitoring? = nil,
        maxReconnectAttempts: Int = 3
    ) {
        self.defaults = defaults
        self.serviceFactory = serviceFactory
        self.maxReconnectAttempts = maxReconnectAttempts

        // Load last connected timestamp
        let timestamp = defaults.double(forKey: lastConnectedAtKey)
        if timestamp > 0 {
            lastConnectedAt = Date(timeIntervalSince1970: timestamp)
        }

        if shouldStartNetworkMonitoring {
            startNetworkMonitoring(pathMonitor ?? SystemNetworkPathMonitor())
        }
    }

    // MARK: - Network Monitoring

    private func startNetworkMonitoring(_ monitor: NetworkPathMonitoring) {
        pathMonitor = monitor
        monitor.start { [weak self] available in
            Task { @MainActor in
                self?.handleNetworkPathChange(available: available)
            }
        }
    }

    private func handleNetworkPathChange(available: Bool) {
        guard available != isNetworkAvailable else { return }
        isNetworkAvailable = available

        delegate?.clientManager(self, didChangeNetworkAvailability: available)

        if available {
            log("Network reachable, resuming connection")
            reconnectTask?.cancel()
            reconnectTask = nil
            if shouldAutoReconnect {
                resumeConnectionIfNeeded()
            }
        } else {
            log("Network appears to be offline")
            reconnectTask?.cancel()
            reconnectTask = nil
            isConnecting = false
            reconnectAttempts = 0
            Task { @MainActor in
                await service?.disconnect()
                service = nil
            }
            if connectionState != .disconnected {
                connectionState = .failed(NetworkOfflineError())
                delegate?.clientManager(self, didChangeState: connectionState)
            }
        }
    }

    // MARK: - Connection

    /// Connects to the server with the given configuration.
    ///
    /// - Parameters:
    ///   - config: The connection configuration.
    ///   - resetReconnectAttempts: Whether to reset the reconnect counter.
    ///   - completion: Optional callback with success/failure result.
    public func connect(
        config: ACPConnectionConfig,
        resetReconnectAttempts: Bool = true,
        completion: ((Bool) -> Void)? = nil
    ) {
        resetInitializationState()
        resetSessionTracking()
        // Transport policy (FR-11): a refused endpoint never reaches the network and is not retried.
        if let refusal = endpointPolicy?(config.endpoint) {
            log("Endpoint refused by policy: \(refusal.localizedDescription)")
            currentConfig = nil
            shouldAutoReconnect = false
            reconnectTask?.cancel()
            reconnectTask = nil
            isConnecting = false
            connectionState = .failed(refusal)
            delegate?.clientManager(self, didChangeState: connectionState)
            resolveContinuation(success: false, completion: completion)
            return
        }
        currentConfig = config
        shouldAutoReconnect = true
        userInitiatedDisconnect = false

        if resetReconnectAttempts {
            reconnectAttempts = 0
        }
        reconnectTask?.cancel()
        reconnectTask = nil

        guard isNetworkAvailable else {
            log("Network offline; waiting to reconnect")
            connectionState = .failed(NetworkOfflineError())
            delegate?.clientManager(self, didChangeState: connectionState)
            isConnecting = false
            resolveContinuation(success: false, completion: completion)
            return
        }

        let clientConfig = ACPClientConfiguration(
            endpoint: config.endpoint,
            authTokenProvider: config.authToken.map { token in { token } },
            additionalHeaders: buildConnectionHeaders(config: config),
            pingInterval: config.pingInterval,
            tls: config.tls
        )

        let encoder = JSONEncoder()
        if config.requiresUnescapedSlashes {
            encoder.outputFormatting.insert(.withoutEscapingSlashes)
        }

        let service = serviceFactory?(clientConfig, encoder) ?? {
            let client = ACPClient(configuration: clientConfig, logger: PrintLogger(), encoder: encoder)
            return ACPService(client: client)
        }()
        service.delegate = self
        // The connection this one replaces is closed here: its receive loop keeps it alive, so it would stay open on
        // the gateway and count against the limit per identity. Its callbacks are ignored, it is no longer `service`.
        let replaced = self.service
        self.service = service
        if let replaced, replaced !== service {
            Task { await replaced.disconnect() }
        }

        isConnecting = true
        connectContinuation = nil

        Task { @MainActor in
            do {
                try await service.connect()
                guard expiredService !== service else { return }
                guard self.service === service else {
                    completion?(false)
                    await service.disconnect()
                    return
                }
                delegate?.clientManager(self, didCreateService: service)
                resolveContinuation(success: true, completion: completion)
            } catch {
                // An attempt that already failed by deadline must not overwrite that state.
                guard expiredService !== service else { return }
                // Another server was picked meanwhile: this failure is not about the connection in use, so it must
                // not change its state or turn its reconnection off.
                guard self.service === service else {
                    completion?(false)
                    return
                }
                log("Connect error: \(error)")
                delegate?.clientManager(self, didEncounterError: error)
                isConnecting = false
                connectionState = .failed(error)
                delegate?.clientManager(self, didChangeState: connectionState)
                resolveContinuation(success: false, completion: completion)
                if ReconnectPolicy.stopsRetrying(error) {
                    shouldAutoReconnect = false
                    log("The gateway refused the credentials; automatic reconnection is off")
                    return
                }
                scheduleReconnectAttempt()
            }
        }
    }

    /// Connects and waits for the result asynchronously. An attempt that runs past `connectDeadline` fails
    /// with `UnreachableEndpointError` instead of waiting forever.
    public func connectAndWait(config: ACPConnectionConfig) async -> Bool {
        await withCheckedContinuation { continuation in
            connectContinuation?.resume(returning: false)
            connectContinuation = nil
            let waiter = AttemptWaiter(continuation)
            let host = config.endpoint.host ?? config.endpoint.absoluteString
            let seconds = connectDeadline
            let deadline = Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: UInt64(seconds * 1_000_000_000))
                guard !Task.isCancelled else { return }
                guard let self else {
                    waiter.finish(false)
                    return
                }
                if self.isConnecting {
                    self.failUnreachable(host: host)
                    waiter.finish(false)
                } else if self.connectionState != .connected {
                    // Already failed, or disconnected, without the completion: do not leave the caller waiting.
                    waiter.finish(false)
                }
                // Connected in the meantime: the connect's own completion resolves the wait with success.
            }
            connect(config: config) { success in
                deadline.cancel()
                waiter.finish(success)
                self.connectContinuation = nil
            }
        }
    }

    /// Fails an attempt that ran past `connectDeadline`. The socket is dropped, so a late reply cannot revive it.
    /// A manager that keeps trying (FR-92) waits and tries again; one with an attempt limit stops here.
    private func failUnreachable(host: String) {
        log("No connection within \(connectDeadline)s to \(host); failing the attempt")
        let stale = service
        expiredService = stale
        service = nil
        isConnecting = false
        shouldAutoReconnect = maxReconnectAttempts == Self.keepTryingReconnects
        reconnectTask?.cancel()
        reconnectTask = nil
        resetInitializationState()
        resetSessionTracking()
        connectionState = .failed(UnreachableEndpointError(host: host))
        delegate?.clientManager(self, didChangeState: connectionState)
        scheduleReconnectAttempt()
        Task { @MainActor in
            await stale?.disconnect()
        }
    }

    /// Disconnects from the server.
    public func disconnect() {
        shouldAutoReconnect = false
        userInitiatedDisconnect = true
        reconnectAttempts = 0
        reconnectTask?.cancel()
        reconnectTask = nil
        resetInitializationState()
        resetSessionTracking()

        let serviceToDisconnect = service

        Task { @MainActor in
            await serviceToDisconnect?.disconnect()
            
            if self.service === serviceToDisconnect {
                self.service = nil
                self.connectionState = .disconnected
                delegate?.clientManager(self, didChangeState: connectionState)
                self.isConnecting = false
            }
        }
    }

    /// Resumes connection if previously connected and not user-disconnected.
    public func resumeConnectionIfNeeded() {
        guard !userInitiatedDisconnect else { return }
        guard isNetworkAvailable else { return }
        guard let config = currentConfig else { return }

        shouldAutoReconnect = true
        reconnectAttempts = 0

        guard !isConnecting else { return }

        if connectionState != .connected {
            connect(config: config, resetReconnectAttempts: true)
        }
    }

    // MARK: - Initialization

    /// Sends initialize if needed and waits for completion.
    public func initializeAndWait(payload: ACPInitializationPayload) async -> Bool {
        if isInitialized { return true }
        guard let service else {
            log("Not connected")
            return false
        }
        guard connectionState == .connected else {
            log("Not connected")
            return false
        }

        return await withCheckedContinuation { continuation in
            initializeContinuation?.resume(returning: false)
            initializeContinuation = continuation
            if isInitializing {
                return
            }

            isInitializing = true
            lastInitializationError = nil

            let seconds = connectDeadline
            let host = currentConfig?.endpoint.host ?? "the server"
            let deadline = Task { @MainActor [weak self] in
                try? await Task.sleep(nanoseconds: UInt64(seconds * 1_000_000_000))
                guard !Task.isCancelled, let self, self.isInitializing else { return }
                self.failUnreachable(host: host)
            }

            Task { @MainActor in
                defer {
                    isInitializing = false
                    deadline.cancel()
                }
                do {
                    let response = try await service.initialize(payload)
                    guard expiredService !== service else { return }
                    let success = response.resultValue != nil
                    isInitialized = success
                    if !success {
                        log("Initialize failed: empty result")
                    }
                    resolveInitialization(success: success)
                } catch {
                    guard expiredService !== service else { return }
                    if let rpcError = (error as? ACPServiceError)?.rpcError,
                       rpcError.message.lowercased().contains("already initialized") {
                        isInitialized = true
                        lastInitializationError = nil
                        log("Initialize skipped: already initialized")
                        resolveInitialization(success: true)
                        return
                    }
                    isInitialized = false
                    lastInitializationError = error
                    log("Initialize error: \(error)")
                    resolveInitialization(success: false)
                }
            }
        }
    }

    private func autoInitializeIfNeeded() {
        guard shouldAutoInitialize else { return }
        guard !isInitialized, !isInitializing else { return }
        guard let payload = initializationPayloadProvider?() else {
            log("Auto-initialize skipped: missing payload provider")
            return
        }

        Task { @MainActor in
            _ = await initializeAndWait(payload: payload)
        }
    }

    // MARK: - Health Check

    /// Verifies the WebSocket connection is alive; reconnects if not.
    public func verifyConnectionHealth() async {
        guard shouldAutoReconnect else { return }
        guard isNetworkAvailable else { return }
        guard !isConnecting else { return }
        guard let config = currentConfig else { return }

        guard let service else {
            connectionState = .disconnected
            delegate?.clientManager(self, didChangeState: connectionState)
            connect(config: config, resetReconnectAttempts: false)
            return
        }

        do {
            try await withTimeout(seconds: healthCheckTimeout) {
                try await service.ping()
            }
        } catch {
            log("Health check failed: \(error.localizedDescription)")
            reconnectTask?.cancel()
            reconnectTask = nil
            await service.disconnect()
            self.service = nil
            connectionState = .disconnected
            delegate?.clientManager(self, didChangeState: connectionState)
            isConnecting = false
            connect(config: config, resetReconnectAttempts: false)
        }
    }

    // MARK: - Reconnection

    /// A connection ended. The wait starts again from the beginning only when that connection lasted long enough to
    /// count as stable (`ReconnectPolicy.isStable`); a short one keeps the growing wait.
    private func noteDropped() {
        if let connectedSince, ReconnectPolicy.isStable(connectedFor: Date().timeIntervalSince(connectedSince)) {
            reconnectAttempts = 0
        }
        connectedSince = nil
    }

    /// Starts the wait before the next attempt. It does nothing while a wait is already running (one retry loop at a
    /// time), while connected or connecting, when offline, in the background or after the attempt limit. Each call
    /// that starts a wait counts one attempt, so one failure counts once even when two signals report it.
    private func scheduleReconnectAttempt() {
        guard shouldAutoReconnect else { return }
        guard reconnectTask == nil else { return }
        guard !isConnecting, connectionState != .connected else { return }
        guard isNetworkAvailable else { return }
        guard ACPClientManager.isAppActive else {
            // In the background no timer runs. Coming back to the foreground connects at once (resumeConnectionIfNeeded).
            return
        }
        guard reconnectAttempts < maxReconnectAttempts else {
            shouldAutoReconnect = false
            log("Reached maximum reconnect attempts (\(maxReconnectAttempts)); stopping auto-retry")
            return
        }
        guard let config = currentConfig else { return }

        reconnectAttempts += 1
        reconnectGeneration += 1
        let generation = reconnectGeneration
        let delay = ReconnectPolicy.delay(
            attempt: reconnectAttempts,
            base: reconnectBaseDelay,
            jitter: reconnectJitter()
        )
        let sleep = reconnectSleep
        reconnectTask = Task { [weak self] in
            await sleep(delay)
            await MainActor.run {
                guard let self, !Task.isCancelled, generation == self.reconnectGeneration else { return }
                self.reconnectTask = nil
                guard self.shouldAutoReconnect,
                      ACPClientManager.isAppActive,
                      self.isNetworkAvailable,
                      self.connectionState != .connected,
                      !self.isConnecting else { return }
                self.connect(config: config, resetReconnectAttempts: false)
            }
        }
    }

    // MARK: - Headers

    private func buildConnectionHeaders(config: ACPConnectionConfig) -> [String: String] {
        var headers: [String: String] = [:]

        // Cloudflare Access headers
        if let cfId = config.cloudflareAccessClientId?.trimmingCharacters(in: .whitespacesAndNewlines),
           !cfId.isEmpty {
            headers["CF-Access-Client-Id"] = cfId
        }
        if let cfSecret = config.cloudflareAccessClientSecret?.trimmingCharacters(in: .whitespacesAndNewlines),
           !cfSecret.isEmpty {
            headers["CF-Access-Client-Secret"] = cfSecret
        }

        return headers
    }

    // MARK: - Helpers

    private func resolveContinuation(success: Bool, completion: ((Bool) -> Void)?) {
        if let continuation = connectContinuation {
            continuation.resume(returning: success)
            connectContinuation = nil
        } else {
            completion?(success)
        }
    }

    private func resolveInitialization(success: Bool) {
        if let continuation = initializeContinuation {
            continuation.resume(returning: success)
            initializeContinuation = nil
        }
    }

    private func resetInitializationState() {
        isInitialized = false
        isInitializing = false
        lastInitializationError = nil
        resolveInitialization(success: false)
    }

    private func resetSessionTracking() {
        materializedSessions.removeAll()
        resumingSessions.removeAll()
    }

    private func log(_ message: String) {
        delegate?.clientManager(self, didLog: message)
    }

    // MARK: - Session Tracking

    public func isSessionMaterialized(_ sessionId: String) -> Bool {
        materializedSessions.contains(sessionId)
    }

    public func markSessionMaterialized(_ sessionId: String) {
        materializedSessions.insert(sessionId)
    }

    /// Forgets that a session was opened, so the next open tries again (used when a gateway subscribe fails).
    public func markSessionUnmaterialized(_ sessionId: String) {
        materializedSessions.remove(sessionId)
    }

    public func isResumingSession(_ sessionId: String) -> Bool {
        resumingSessions.contains(sessionId)
    }

    public func setResumingSession(_ sessionId: String, isResuming: Bool) {
        if isResuming {
            resumingSessions.insert(sessionId)
        } else {
            resumingSessions.remove(sessionId)
        }
    }

    public func resetSessionState() {
        resetSessionTracking()
    }
}

// MARK: - ACPServiceDelegate

extension ACPClientManager: ACPServiceDelegate {
    public func acpService(_ service: ACPService, didReceiveNotification notification: ACP.AnyMessage) {
        guard service === self.service else { return }
        delegate?.clientManager(self, didReceiveNotification: notification)
    }

    public func acpService(_ service: ACPService, didReceiveMessage message: ACPWireMessage) {
        guard service === self.service else { return }
        delegate?.clientManager(self, didReceiveMessage: message)
    }

    public func acpService(_ service: ACPService, willSend request: ACP.AnyRequest) {
        guard service === self.service else { return }
        delegate?.clientManager(self, willSendRequest: request)
    }

    public func acpService(_ service: ACPService, didChangeState state: ACPConnectionState) {
        guard service === self.service else { return }

        connectionState = state
        isConnecting = (state == .connecting)

        delegate?.clientManager(self, didChangeState: state)

        switch state {
        case .connected:
            isConnecting = false
            // The wait is not reset here: a connection that drops at once must not restart the wait (see noteDropped).
            connectedSince = Date()
            reconnectTask?.cancel()
            reconnectTask = nil
            let now = Date()
            lastConnectedAt = now
            defaults.set(now.timeIntervalSince1970, forKey: lastConnectedAtKey)
            resolveContinuation(success: true, completion: nil)
            autoInitializeIfNeeded()

        case .failed(let error):
            isConnecting = false
            resetInitializationState()
            resetSessionTracking()
            resolveContinuation(success: false, completion: nil)
            noteDropped()
            if ReconnectPolicy.stopsRetrying(error) {
                shouldAutoReconnect = false
                log("The gateway refused the credentials; automatic reconnection is off")
                return
            }
            scheduleReconnectAttempt()

        case .disconnected:
            isConnecting = false
            resetInitializationState()
            resetSessionTracking()
            noteDropped()
            scheduleReconnectAttempt()

        case .connecting:
            break
        }
    }

    public func acpService(_ service: ACPService, didEncounterError error: Error) {
        guard service === self.service else { return }
        delegate?.clientManager(self, didEncounterError: error)
        if connectionState != .connected {
            scheduleReconnectAttempt()
        }
    }

    // MARK: - Testing Support

    /// Sets a service for testing purposes.
    /// This allows tests to inject a pre-configured service for verifying message sending.
    public func setServiceForTesting(_ testService: ACPService?) {
        service = testService
        if testService != nil {
            connectionState = .connected
        }
    }
}

// MARK: - Attempt Waiter

/// Resumes the continuation of one connect attempt exactly once. Later calls do nothing.
@MainActor
private final class AttemptWaiter {
    private var continuation: CheckedContinuation<Bool, Never>?

    init(_ continuation: CheckedContinuation<Bool, Never>) {
        self.continuation = continuation
    }

    func finish(_ success: Bool) {
        continuation?.resume(returning: success)
        continuation = nil
    }
}

// MARK: - Timeout Helper

private func withTimeout<T: Sendable>(seconds: Double, operation: @Sendable @escaping () async throws -> T) async throws -> T {
    try await withThrowingTaskGroup(of: T.self) { group in
        group.addTask {
            try await operation()
        }
        group.addTask {
            try await Task.sleep(nanoseconds: UInt64(seconds * 1_000_000_000))
            throw CancellationError()
        }
        let result = try await group.next()!
        group.cancelAll()
        return result
    }
}