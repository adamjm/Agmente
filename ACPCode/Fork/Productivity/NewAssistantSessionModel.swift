import Foundation

/// Logic for the New sandboxed session screen (plan 6.8). The shell switch needs a confirmation first.
@MainActor
final class NewAssistantSessionModel: ObservableObject {
    static let assistantTitle = "Assistant"
    static let assistantDetail = "Runs on your Mac"
    static let filesDetail = "Its own workspace only"
    static let networkDetail = "The model and your tools. Other programs on this Mac are reachable too."
    static let shellDetail = "Needed only for coding work"
    static let shellConfirmationTitle = "Turn on shell commands?"
    static let shellConfirmationText = "Shell commands let the assistant run commands in its own sandbox, for coding work. It can change files in its workspace. Commands can reach other programs on this Mac and any host the sandbox allows."
    static let sandboxNote = "The sandbox is fixed once the session starts. Tool rules can change at any time."

    @Published private(set) var servers: [ProdServer] = []
    @Published private(set) var enabledIds: Set<String> = []
    @Published private(set) var shellOn = false
    @Published private(set) var shellConfirmationPending = false
    @Published private(set) var isLoading = false
    @Published private(set) var isStarting = false
    @Published private(set) var isOffline = false
    @Published private(set) var errorMessage: String?
    @Published private(set) var hasLoaded = false
    /// Set after a successful start. One screen starts one session.
    @Published private(set) var startedSessionId: String?

    private let service: any ProductivityService
    private var loadCount = 0

    init(service: any ProductivityService) {
        self.service = service
    }

    /// Start waits for the server list, and is disabled while starting, after a start, and offline.
    var canStart: Bool {
        hasLoaded && !isLoading && !isStarting && !isOffline && startedSessionId == nil
    }

    func load() async {
        loadCount += 1
        let current = loadCount
        isLoading = true
        defer { if current == loadCount { isLoading = false } }
        do {
            let loaded = try await service.servers()
            guard current == loadCount else { return }
            // A reload keeps the person's switches. Only servers not seen before get the default.
            let known = Set(servers.map(\.id))
            let kept = loaded.filter { known.contains($0.id) ? enabledIds.contains($0.id) && $0.isReachable : startsOn($0) }
            enabledIds = Set(kept.map(\.id))
            servers = loaded
            hasLoaded = true
            isOffline = false
            errorMessage = nil
        } catch {
            guard current == loadCount, !(error is CancellationError) else { return }
            isOffline = (error as? ProductivityError) == .offline
            errorMessage = ProdToolCopy.message(for: error)
        }
    }

    /// A server starts on when it answers, has no tools to review, and has at least one tool that runs or asks.
    private func startsOn(_ server: ProdServer) -> Bool {
        server.isReachable && server.toReview == 0 && (server.count(.runs) + server.count(.asks)) > 0
    }

    func isOn(_ id: String) -> Bool {
        enabledIds.contains(id)
    }

    /// An unreachable server cannot be switched on.
    func setEnabled(_ id: String, _ on: Bool) {
        guard let server = servers.first(where: { $0.id == id }), server.isReachable else { return }
        if on {
            enabledIds.insert(id)
        } else {
            enabledIds.remove(id)
        }
    }

    /// "2 tools to review", "Can't be reached", or "3 run, 2 ask".
    func subtitle(for server: ProdServer) -> String {
        if server.toReview > 0 { return server.toReview == 1 ? "1 tool to review" : "\(server.toReview) tools to review" }
        if !server.isReachable { return "Can't be reached" }
        return "\(server.count(.runs)) run, \(server.count(.asks)) ask"
    }

    /// Turning the shell on waits for confirmation. Turning it off applies at once.
    func requestShell(_ on: Bool) {
        if on {
            shellConfirmationPending = true
        } else {
            shellOn = false
        }
    }

    func confirmShell() {
        shellOn = true
        shellConfirmationPending = false
    }

    func cancelShell() {
        shellConfirmationPending = false
    }

    func start(onStart: @escaping (String) -> Void) async {
        guard canStart else { return }
        isStarting = true
        defer { isStarting = false }
        let ids = servers.map(\.id).filter { enabledIds.contains($0) }
        do {
            let sessionId = try await service.startSession(serverIds: ids, shell: shellOn)
            errorMessage = nil
            startedSessionId = sessionId
            onStart(sessionId)
        } catch {
            errorMessage = ProdToolCopy.message(for: error)
        }
    }
}
