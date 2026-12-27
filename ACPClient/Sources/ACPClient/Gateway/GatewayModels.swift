import Foundation
import ACP

// Types for the gateway's `_acpcode/*` methods (docs/SPEC.md 6.2, DECISIONS D-024 to D-037).

public struct GatewayProject: Codable, Equatable, Hashable, Sendable, Identifiable {
    public let id: String
    public let name: String
    public let path: String
    public let defaultMode: String?
    /// The id of the runner (agent) the project was made with (multi-runner). Nil when the gateway sends
    /// none or an empty string, as it does for very old projects.
    public let runner: String?
    /// True when the gateway answers this project's permission requests itself with an allow option
    /// (D-124). False when the gateway sends none, as an older gateway does.
    public let autoApprove: Bool
    /// True when the project has a `.bob/mcp.json` with at least one server, which the agent starts itself (simplify
    /// 4.1). The project screen says so. False when the gateway sends none.
    public let ownMcp: Bool
    /// The id of the project this one is a git worktree of. Nil for an ordinary project, and when the gateway
    /// sends none or an empty string. A worktree project is never itself the parent of another.
    public let parentId: String?
    /// The git branch of a worktree project (`acpcode/<runner>/<8 hex>`). Nil otherwise.
    public let branch: String?
    /// The project's kind. The gateway sends `productivity` for the workspace (D-138) and no kind for an ordinary
    /// project, so nil means ordinary. An empty string decodes to nil.
    public let kind: String?

    public init(id: String, name: String, path: String, defaultMode: String? = nil, runner: String? = nil, autoApprove: Bool = false, ownMcp: Bool = false, parentId: String? = nil, branch: String? = nil, kind: String? = nil) {
        self.id = id
        self.name = name
        self.path = path
        self.defaultMode = defaultMode
        self.runner = runner
        self.autoApprove = autoApprove
        self.ownMcp = ownMcp
        self.parentId = parentId
        self.branch = branch
        self.kind = kind
    }

    private enum CodingKeys: String, CodingKey {
        case id, name, path, defaultMode, runner, autoApprove, ownMcp, parentId, branch, kind
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decode(String.self, forKey: .id)
        name = try container.decode(String.self, forKey: .name)
        path = try container.decode(String.self, forKey: .path)
        defaultMode = try container.decodeIfPresent(String.self, forKey: .defaultMode)
        runner = try container.decodeIfPresent(String.self, forKey: .runner).flatMap { $0.isEmpty ? nil : $0 }
        autoApprove = try container.decodeIfPresent(Bool.self, forKey: .autoApprove) ?? false
        ownMcp = try container.decodeIfPresent(Bool.self, forKey: .ownMcp) ?? false
        parentId = try container.decodeIfPresent(String.self, forKey: .parentId).flatMap { $0.isEmpty ? nil : $0 }
        branch = try container.decodeIfPresent(String.self, forKey: .branch).flatMap { $0.isEmpty ? nil : $0 }
        kind = try container.decodeIfPresent(String.self, forKey: .kind).flatMap { $0.isEmpty ? nil : $0 }
    }

    /// True for the productivity workspace (D-138). Its approvals have no answer control outside the app (D-142).
    public var isProductivityWorkspace: Bool { kind == "productivity" }

    /// True when this project is a git worktree of another project.
    public var isWorktree: Bool { parentId != nil }
}

/// One agent the gateway can run (multi-runner), as `initialize` lists it in `_meta["acpcode/gateway"]`.
public struct GatewayRunner: Decodable, Equatable, Sendable {
    public let id: String
    public let name: String
    /// "none", "sandbox", "container", "vm" or "unknown", as `initialize` gives it (D-167). Nil when absent.
    public let isolation: String?
    /// True when the runner may run the productivity workspace (D-164). False when absent.
    public let productivity: Bool
    /// True when a coding session on this runner gets gateway MCP servers through the gateway's proxy
    /// (D-168). An older gateway does not send it, so it reads as false.
    public let mcpProxy: Bool

    public init(id: String, name: String, isolation: String? = nil, productivity: Bool = false, mcpProxy: Bool = false) {
        self.id = id
        self.name = name
        self.isolation = isolation
        self.productivity = productivity
        self.mcpProxy = mcpProxy
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decode(String.self, forKey: .id)
        name = try container.decode(String.self, forKey: .name)
        isolation = (try? container.decodeIfPresent(String.self, forKey: .isolation)) ?? nil
        productivity = (try? container.decodeIfPresent(Bool.self, forKey: .productivity)) == true
        mcpProxy = (try? container.decodeIfPresent(Bool.self, forKey: .mcpProxy)) == true
    }

    private enum CodingKeys: String, CodingKey {
        case id, name, isolation, productivity, mcpProxy
    }
}

/// A session's status in the gateway's index (D-030). An unknown value from a newer gateway decodes
/// as `.unknown`, so the list still shows.
public enum GatewaySessionStatus: Equatable, Hashable, Sendable {
    case idle
    case running
    case awaitingApproval
    case error
    case unknown(String)

    public var rawValue: String {
        switch self {
        case .idle: return "idle"
        case .running: return "running"
        case .awaitingApproval: return "awaiting_approval"
        case .error: return "error"
        case .unknown(let value): return value
        }
    }

    public init(rawValue: String) {
        switch rawValue {
        case "idle": self = .idle
        case "running": self = .running
        case "awaiting_approval": self = .awaitingApproval
        case "error": self = .error
        default: self = .unknown(rawValue)
        }
    }
}

extension GatewaySessionStatus: Codable {
    public init(from decoder: Decoder) throws {
        self.init(rawValue: try decoder.singleValueContainer().decode(String.self))
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        try container.encode(rawValue)
    }
}

/// The gateway's answer to `_acpcode/sessions/setAutoApprove` (D-124 amended): the session's stored value and the
/// value that applies now. `enabled` is nil when the session inherits its project's switch.
public struct GatewaySessionAutoApprove: Codable, Equatable, Hashable, Sendable {
    public let sessionId: String
    /// The stored setting: true, false, or nil for inherit.
    public let enabled: Bool?
    /// The setting that applies to the next request: the stored value, else the project's switch.
    public let effective: Bool

    public init(sessionId: String, enabled: Bool?, effective: Bool) {
        self.sessionId = sessionId
        self.enabled = enabled
        self.effective = effective
    }

    private enum CodingKeys: String, CodingKey {
        case sessionId, enabled, effective
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        sessionId = try container.decode(String.self, forKey: .sessionId)
        // A null `enabled` decodes to nil (inherit), so decodeIfPresent is used for it.
        enabled = try container.decodeIfPresent(Bool.self, forKey: .enabled)
        effective = try container.decode(Bool.self, forKey: .effective)
    }
}

public struct GatewaySession: Codable, Equatable, Hashable, Sendable, Identifiable {
    public let sessionId: String
    public let projectId: String
    public let title: String?
    public let status: GatewaySessionStatus
    /// ISO 8601 UTC with milliseconds.
    public let lastActivity: String
    public let headSeq: Int
    public let unread: Int
    /// The gateway flags a running turn that has had no event for a long time, with no approval open (D-106). It
    /// changes nothing by itself. Nil when an older gateway does not send the field.
    public let stalled: Bool?
    /// The id of the runner the session runs on (the session's own, else its project's). Nil when the gateway
    /// sends none or an empty string, as an older gateway does.
    public let runner: String?
    /// The session's own auto-approve setting (D-124 amended). Nil means inherit: the session follows its project's
    /// switch. True or false is the session's own choice, which overrides the project. Nil when an older gateway
    /// does not send the field.
    public let autoApprove: Bool?

    public var id: String { sessionId }

    /// True when the gateway flags this session as stalled (D-106).
    public var isStalled: Bool { stalled == true }

    public init(sessionId: String, projectId: String, title: String?, status: GatewaySessionStatus, lastActivity: String, headSeq: Int, unread: Int, stalled: Bool? = nil, runner: String? = nil, autoApprove: Bool? = nil) {
        self.sessionId = sessionId
        self.projectId = projectId
        self.title = title
        self.status = status
        self.lastActivity = lastActivity
        self.headSeq = headSeq
        self.unread = unread
        self.stalled = stalled
        self.runner = runner
        self.autoApprove = autoApprove
    }

    private enum CodingKeys: String, CodingKey {
        case sessionId, projectId, title, status, lastActivity, headSeq, unread, stalled, runner, autoApprove
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        sessionId = try container.decode(String.self, forKey: .sessionId)
        projectId = try container.decode(String.self, forKey: .projectId)
        title = try container.decodeIfPresent(String.self, forKey: .title)
        status = try container.decode(GatewaySessionStatus.self, forKey: .status)
        lastActivity = try container.decode(String.self, forKey: .lastActivity)
        headSeq = try container.decode(Int.self, forKey: .headSeq)
        unread = try container.decode(Int.self, forKey: .unread)
        stalled = try container.decodeIfPresent(Bool.self, forKey: .stalled)
        runner = try container.decodeIfPresent(String.self, forKey: .runner).flatMap { $0.isEmpty ? nil : $0 }
        autoApprove = try container.decodeIfPresent(Bool.self, forKey: .autoApprove)
    }

    /// `lastActivity` as a date, or nil when it is not in the gateway's format.
    public var lastActivityDate: Date? { GatewayDates.parse(lastActivity) }

    /// A copy with the session's own auto-approve replaced (D-128). Every other field is kept.
    public func withAutoApprove(_ value: Bool?) -> GatewaySession {
        GatewaySession(sessionId: sessionId, projectId: projectId, title: title, status: status, lastActivity: lastActivity,
                       headSeq: headSeq, unread: unread, stalled: stalled, runner: runner, autoApprove: value)
    }
}

enum GatewayDates {
    /// The most distinct texts kept. A session's `lastActivity` changes a few times per turn, so a long run sees a
    /// few thousand at most; when the cap is hit the cache starts over, which is cheaper than tracking recency.
    static let maxCachedDates = 4096

    /// One formatter for every parse, behind a lock (D-131), and a cache of parsed texts (D-132). The home's session
    /// sort ran again on every body evaluation during a replay, and each parse went through ICU
    /// (`icu::SimpleDateFormat::parse`, 15% of main-thread samples in the second iPhone Air trace). A text is parsed
    /// once per process; an unparsable text is remembered too.
    private final class Parser: @unchecked Sendable {
        private struct Entry { let date: Date? }
        private let lock = NSLock()
        private var cache: [String: Entry] = [:]
        private let formatter: ISO8601DateFormatter = {
            let formatter = ISO8601DateFormatter()
            formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
            return formatter
        }()

        func date(from text: String) -> Date? {
            lock.lock()
            defer { lock.unlock() }
            if let hit = cache[text] { return hit.date }
            let date = formatter.date(from: text)
            if cache.count >= GatewayDates.maxCachedDates { cache.removeAll(keepingCapacity: true) }
            cache[text] = Entry(date: date)
            return date
        }

        var count: Int {
            lock.lock()
            defer { lock.unlock() }
            return cache.count
        }
    }

    private static let shared = Parser()

    static func parse(_ text: String) -> Date? {
        shared.date(from: text)
    }

    /// How many texts the cache holds now (tests only).
    static var cachedCount: Int { shared.count }
}

public extension ACP.Value {
    /// Decodes this JSON value as `T`.
    func decoded<T: Decodable>(as type: T.Type = T.self) throws -> T {
        let data = try JSONEncoder().encode(self)
        return try JSONDecoder().decode(T.self, from: data)
    }
}
