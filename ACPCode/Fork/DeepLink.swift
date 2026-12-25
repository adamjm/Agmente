import Foundation

/// Links into the app: `acpcode://session/<server id>/<session id>` opens a session (PLAN 3.20).
///
/// Any app or web page can open this URL, so a link only ever navigates: it opens a session the
/// person could open by hand. It never sends a prompt, answers an approval or changes a setting.
/// The parser is strict: a wrong scheme, host, id or an extra path part is refused.
enum DeepLink: Equatable {
    case session(serverId: UUID, sessionId: String)
    /// `acpcode://productivity/<page>`: opens a productivity page (D-152). Navigation only.
    case productivity(ProductivityLink)

    static let scheme = "acpcode"
    static let maxSessionIdLength = 200

    /// The productivity pages a link or a push may open. Nothing else: a link never names an action.
    enum ProductivityLink: String, CaseIterable, Equatable {
        case approvals
        case routines

        var page: ProductivityPage {
            switch self {
            case .approvals: return .approvals
            case .routines: return .routines
            }
        }
    }

    static func parse(_ url: URL) -> DeepLink? {
        guard url.scheme?.lowercased() == scheme, url.user == nil, url.password == nil, url.port == nil else { return nil }
        let parts = url.pathComponents.filter { $0 != "/" }
        switch url.host?.lowercased() {
        case "session":
            guard parts.count == 2, let serverId = UUID(uuidString: parts[0]), isValidSessionId(parts[1]) else { return nil }
            return .session(serverId: serverId, sessionId: parts[1])
        case "productivity":
            // The page name is matched exactly (lower case), so a mistyped or unknown page is refused.
            guard parts.count == 1, let page = ProductivityLink(rawValue: parts[0]) else { return nil }
            return .productivity(page)
        default:
            return nil
        }
    }

    /// The link for a session. `parse(link.url)` gives the link back.
    var url: URL {
        switch self {
        case .session(let serverId, let sessionId):
            var allowed = CharacterSet.urlPathAllowed
            allowed.remove("/")
            let encoded = sessionId.addingPercentEncoding(withAllowedCharacters: allowed) ?? sessionId
            return URL(string: "\(Self.scheme)://session/\(serverId.uuidString)/\(encoded)")!
        case .productivity(let link):
            return URL(string: "\(Self.scheme)://productivity/\(link.rawValue)")!
        }
    }

    /// A pairing code (`acpcode-pair:`) is never a link. The app does not register that scheme, and a link
    /// that reaches it changes nothing: the code is scanned or pasted in the add-server form (PLAN 27.1, D-041).
    static func isPairingCodeLink(_ url: URL) -> Bool {
        url.scheme?.lowercased() == PairingCode.scheme
    }

    static let pairingLinkNotice = "Pairing codes are scanned or pasted in the app. This link did nothing."

    static func isValidSessionId(_ id: String) -> Bool {
        !id.isEmpty
            && id.count <= maxSessionIdLength
            && !id.contains("/")
            && id.unicodeScalars.allSatisfy { !CharacterSet.controlCharacters.contains($0) }
    }

    /// The page a productivity push opens (D-149, `push.BuildRun`). The gateway sends `event` only, with
    /// `actions_waiting` for proposals that need the owner (Approvals), and `run_failed` or `run_missed` for a
    /// routine that did not run (Routines). Any other event, or a missing or non-text one, is not a productivity push.
    static func fromProductivityPush(userInfo: [AnyHashable: Any]) -> DeepLink? {
        guard let event = userInfo["event"] as? String else { return nil }
        switch event {
        case "actions_waiting": return .productivity(.approvals)
        case "run_failed", "run_missed": return .productivity(.routines)
        default: return nil
        }
    }

    /// The session id in a push notification's payload (D-038: `sessionId` and `event`, nothing else
    /// that matters here). The payload names no server, so the caller says which one it came from.
    static func fromPush(userInfo: [AnyHashable: Any], serverId: UUID) -> DeepLink? {
        guard let sessionId = userInfo["sessionId"] as? String, isValidSessionId(sessionId) else { return nil }
        return .session(serverId: serverId, sessionId: sessionId)
    }
}

enum DeepLinkOutcome: Equatable {
    /// Open this session on the (now selected) server.
    case open(sessionId: String)
    /// Not a link this app understands.
    case invalid
    /// A link to a server this device does not have.
    case unknownServer
    /// A productivity page, on a gateway that has the workspace (D-138). The caller shows it.
    case productivity(DeepLink.ProductivityLink)
    /// A productivity link on a server that has no workspace (or no gateway): nothing changes.
    case productivityUnavailable
    /// The server has not answered `initialize` yet (a cold launch from a push). The caller keeps the
    /// link until the answer says whether the workspace is there.
    case productivityPending(DeepLink.ProductivityLink)
}

/// What is known about the selected server's productivity workspace.
enum ProductivityReadiness: Equatable {
    /// No `initialize` answer yet, so it is too early to say.
    case unknown
    case available
    case unavailable
}
