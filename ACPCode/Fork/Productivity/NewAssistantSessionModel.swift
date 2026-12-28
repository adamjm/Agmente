import Foundation
import ACPClient

/// Logic for the New sandboxed session screen (plan 6.8). The shell switch needs a confirmation first.
@MainActor
final class NewAssistantSessionModel: ObservableObject {
    static let assistantTitle = "Assistant"
    static let assistantDetail = "Runs on your Mac"
    static let filesDetail = "Its own workspace only"
    static let networkDetail = "The model and your tools. Other programs on this Mac are reachable too."
    static let shellDetail = "Needed only for coding work"
    static let shellOnText = "Shell commands on"
    static let shellMissingText = "Shell commands are not set up on this gateway."
    static let shellConfirmationTitle = "Turn on shell commands?"
    static let shellConfirmationText = "Shell commands let the assistant run commands in its own sandbox, for coding work. It can change files in its workspace. Commands can reach other programs on this Mac and any host the sandbox allows."
    static let sandboxNote = "The sandbox is fixed once the session starts. Tool choices can change at any time."

    @Published private(set) var servers: [ProdServer] = []
    /// The servers a new session gets: the ones on for new sessions on the Tools screen, when they answer (simplify 5).
    /// The sheet does not change them, so one switch means one thing.
    @Published private(set) var sessionServerIds: [String] = []
    @Published private(set) var shellOn = false
    @Published private(set) var shellConfirmationPending = false
    @Published private(set) var isLoading = false
    @Published private(set) var isStarting = false
    @Published private(set) var isOffline = false
    @Published private(set) var errorMessage: String?
    @Published private(set) var hasLoaded = false
    /// Set after a successful start. One screen starts one session.
    @Published private(set) var startedSessionId: String?
    /// The runner picked from the menu, or nil for the workspace default. The menu shows with two or more choices.
    @Published private(set) var runnerId: String?
    /// The runners the menu offers (D-164). The runner with shell commands is not one of them: the switch picks it.
    @Published private(set) var runnerChoices: [GatewayRunner] = []
    private var offeredRunners: [GatewayRunner] = []
    /// The runner that the shell switch belongs to, or nil until the gateway has said.
    private var standardRunner: String?
    /// True when the gateway said it has no runner with shell commands.
    private var shellMissing = false

    private let service: any ProductivityService
    private var loadCount = 0

    /// Sets the runner choices the gateway offers (the caller reads them from `BuilderAvailability`).
    func setRunnerChoices(_ runners: [GatewayRunner]) {
        offeredRunners = runners
    }

    /// Splits the offered runners into the menu and the shell switch.
    func setWorkspaceRunners(standard: String, shell: String) {
        standardRunner = standard
        shellMissing = shell.isEmpty
        if shellMissing { shellOn = false }
        runnerChoices = offeredRunners.filter { $0.id != shell && $0.shellOf == nil }
        if runnerId == nil || !runnerChoices.contains(where: { $0.id == runnerId }) {
            runnerId = runnerChoices.contains { $0.id == standard } ? standard : nil
        }
    }

    /// Another agent has no shell commands here, so the switch goes off with the change.
    func chooseRunner(_ id: String) {
        runnerId = id
        if !shellAllowed { shellOn = false }
    }

    var shellAllowed: Bool { !shellMissing && (runnerId == nil || runnerId == standardRunner) }

    /// The line under the switch: why it cannot be turned on, or that it starts off.
    var shellNote: String {
        if shellMissing { return Self.shellMissingText }
        guard !shellAllowed else { return NewSessionCopy.shellOffEachTimeFooter }
        let name = runnerChoices.first { $0.id == standardRunner }?.name ?? Self.assistantTitle
        return "Only \(name) can run shell commands here."
    }

    /// The second line of the Options row: what differs from the default.
    var optionsLine: String { shellOn ? Self.shellOnText : NewSessionOptionsSummary.defaultText }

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
            let rows = try await service.toolsServers()
            let runners = try await (service as? GatewayProductivityService)?.workspaceRunners()
            guard current == loadCount else { return }
            if let runners { setWorkspaceRunners(standard: runners.standard, shell: runners.shell) }
            servers = rows.map(\.server)
            sessionServerIds = Self.sessionServerIds(rows)
            hasLoaded = true
            isOffline = false
            errorMessage = nil
        } catch {
            guard current == loadCount, !(error is CancellationError) else { return }
            isOffline = (error as? ProductivityError) == .offline
            errorMessage = ProdToolCopy.message(for: error)
        }
    }

    /// The servers a new session starts with: the ones on for new sessions on the Tools screen that answer (simplify 5).
    /// Every place that starts a Productivity session uses this one rule.
    static func sessionServerIds(_ rows: [ToolsServer]) -> [String] {
        rows.filter { $0.entry?.defaultEnabled == true && $0.server.isReachable }.map(\.server.id)
    }

    /// Whether a new session gets the server (the Tools switch, and it answers now).
    func getsServer(_ id: String) -> Bool {
        sessionServerIds.contains(id)
    }

    /// "2 tools to review", "Can't be reached", or "3 allowed, 2 ask".
    func subtitle(for server: ProdServer) -> String {
        if server.toReview > 0 { return server.toReview == 1 ? "1 tool to review" : "\(server.toReview) tools to review" }
        if !server.isReachable { return "Can't be reached" }
        return "\(server.count(.runs)) allowed, \(server.count(.asks)) ask"
    }

    /// Turning the shell on waits for confirmation. Turning it off applies at once.
    func requestShell(_ on: Bool) {
        if on {
            guard shellAllowed else { return }
            shellConfirmationPending = true
        } else {
            shellOn = false
        }
    }

    func confirmShell() {
        shellOn = shellAllowed
        shellConfirmationPending = false
    }

    func cancelShell() {
        shellConfirmationPending = false
    }

    func start(onStart: @escaping (String) -> Void) async {
        guard canStart else { return }
        isStarting = true
        defer { isStarting = false }
        let ids = sessionServerIds
        do {
            let sessionId: String
            if let gateway = service as? GatewayProductivityService {
                sessionId = try await gateway.startSession(serverIds: ids, shell: shellOn, runner: runnerId)
            } else {
                sessionId = try await service.startSession(serverIds: ids, shell: shellOn)
            }
            errorMessage = nil
            startedSessionId = sessionId
            onStart(sessionId)
        } catch {
            errorMessage = ProdToolCopy.message(for: error)
        }
    }
}
