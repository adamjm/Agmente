import Foundation
import ACPClient

/// Copy, symbols and status words shared by the tool screens (plan 6.6 to 6.8).
/// Status is always a word and a glyph, never colour alone (D-103).
enum ProdToolCopy {
    static func word(_ rule: ProdRule) -> String {
        switch rule {
        case .runs: return "Runs"
        case .asks: return "Asks"
        case .off: return "Off"
        }
    }

    static func glyph(_ rule: ProdRule) -> String {
        switch rule {
        case .runs: return "checkmark"
        case .asks: return "exclamationmark.circle"
        case .off: return "nosign"
        }
    }

    static func tone(_ rule: ProdRule) -> ForkTone {
        switch rule {
        case .runs: return .ok
        case .asks: return .approval
        case .off: return .neutral
        }
    }

    static func message(for error: Error) -> String {
        (error as? ProductivityError)?.message ?? "Something went wrong. Try again."
    }

    static func symbol(for server: ProdServer) -> String {
        switch server.name.lowercased() {
        case "mail": return "envelope"
        case "calendar": return "calendar"
        case "tasks": return "checkmark.circle"
        case "notes": return "doc.text"
        case "files": return "folder"
        default: return "puzzlepiece"
        }
    }
}

/// A pill on a server row: a word, a glyph and a tone.
struct ToolsBadge: Equatable {
    let text: String
    let glyph: String
    let tone: ForkTone
}

/// Logic for the Tools screen (plan 6.6). The view only renders what this model returns.
@MainActor
final class ToolsModel: ObservableObject {
    static let intro = "Servers on your gateway. Set what each tool may do, then add them to a session or routine."
    static let emptyText = "No tool servers yet. Add one in Settings, under MCP servers, or on your Mac."
    static let footer = "Add servers and sign-ins on your Mac. Sign-in details never reach this phone or the agent."
    static let footerWithAdmin = "Add a server here, or on your Mac. Sign-in details never reach this phone or the agent."

    @Published private(set) var servers: [ProdServer] = []
    @Published private(set) var isLoading = false
    @Published private(set) var hasLoaded = false
    /// True when the gateway cannot be reached. The last list stays on screen, and its rows cannot be opened.
    @Published private(set) var isOffline = false
    @Published private(set) var errorMessage: String?

    private let service: any ProductivityService
    private var loadCount = 0

    init(service: any ProductivityService) {
        self.service = service
        ProductivityChangeHub.shared.register(self)
    }

    func load() async {
        loadCount += 1
        let current = loadCount
        isLoading = true
        defer { if current == loadCount { isLoading = false } }
        do {
            let loaded = try await service.servers()
            // A newer load has started: this answer is stale.
            guard current == loadCount else { return }
            servers = loaded
            isOffline = false
            errorMessage = nil
        } catch {
            guard current == loadCount, !(error is CancellationError) else { return }
            isOffline = (error as? ProductivityError) == .offline
            errorMessage = ProdToolCopy.message(for: error)
        }
        hasLoaded = true
    }

    /// Servers with nothing to look at: all their tools are set, and the server answers.
    var ready: [ProdServer] {
        servers.filter { !needsAttention($0) }
    }

    /// Servers that cannot be reached, or that have new or changed tools waiting.
    var needsAttention: [ProdServer] {
        servers.filter { needsAttention($0) }
    }

    private func needsAttention(_ server: ProdServer) -> Bool {
        !server.isReachable || server.toReview > 0
    }

    /// "3 run by themselves, 2 ask, 3 off". A zero "off" is left out, as the wireframe does.
    func summary(for server: ProdServer) -> String {
        let runs = server.count(.runs)
        var parts = [runs == 1 ? "1 runs by itself" : "\(runs) run by themselves", "\(server.count(.asks)) ask"]
        if server.count(.off) > 0 {
            parts.append("\(server.count(.off)) off")
        }
        return parts.joined(separator: ", ")
    }

    /// The second line of a row that needs attention, or nil when the summary is shown instead.
    func attentionText(for server: ProdServer) -> String? {
        if !server.isReachable {
            if let since = server.unreachableSince {
                return "Can't be reached since \(ProdFormat.time(since))"
            }
            return "Can't be reached"
        }
        if server.toReview > 0 {
            return server.toReview == 1
                ? "1 new or changed tool is off"
                : "\(server.toReview) new or changed tools are off"
        }
        return nil
    }

    /// The text a row shows under its name: the attention text if any, else the summary.
    func detail(for server: ProdServer) -> String {
        attentionText(for: server) ?? summary(for: server)
    }

    func badge(for server: ProdServer) -> ToolsBadge? {
        if !server.isReachable {
            return ToolsBadge(text: "Offline", glyph: "exclamationmark.triangle", tone: .error)
        }
        if server.toReview > 0 {
            return ToolsBadge(text: "Review", glyph: "exclamationmark.circle", tone: .approval)
        }
        return nil
    }

    /// The "Used by" row: the routines that use any server, each named once.
    var routineTitle: String? {
        let names = routineNames
        guard !names.isEmpty else { return nil }
        return names.count == 1 ? "1 routine" : "\(names.count) routines"
    }

    var routineDetail: String? {
        guard let first = routineNames.first else { return nil }
        let more = routineNames.count - 1
        return more == 0 ? first : "\(first) and \(more) more"
    }

    private var routineNames: [String] {
        var seen: [String] = []
        for name in servers.flatMap(\.usedByRoutines) where !seen.contains(name) {
            seen.append(name)
        }
        return seen
    }
}


// MARK: - Gateway change notices (`_acpcode/productivity/changed`)

extension ToolsModel: ProductivityChangeListener {
    var changeServerId: String? { nil }
    var watchedChanges: Set<GatewayProductivityChange> { [.rules] }

    func productivityChanged(_ changed: Set<GatewayProductivityChange>) async {
        await load()
    }
}
