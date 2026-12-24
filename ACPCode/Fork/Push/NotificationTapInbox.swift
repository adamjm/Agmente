import Foundation

extension Notification.Name {
    /// Posted when the person taps a notification; the tap itself waits in `NotificationTapInbox`.
    static let acpcodeOpenDeepLink = Notification.Name("ACPCodeOpenDeepLink")
}

/// Where a notification tap asks the app to go. It only ever names a place (D-041).
enum NotificationTap: Equatable {
    /// A session on the selected server (D-038: the payload names no server).
    case session(String)
    case link(URL)

    static func from(userInfo: [AnyHashable: Any]) -> NotificationTap? {
        // A productivity push (D-149) names a page, never a session.
        if let link = DeepLink.fromProductivityPush(userInfo: userInfo) { return .link(link.url) }
        guard let sessionId = userInfo["sessionId"] as? String, DeepLink.isValidSessionId(sessionId) else { return nil }
        return .session(sessionId)
    }
}

/// Holds a tap until the root view takes it. A tap that launches the app can arrive before the view
/// listens, and a posted notification alone would then be lost.
@MainActor
final class NotificationTapInbox {
    static let shared = NotificationTapInbox()

    private var pending: NotificationTap?
    private let center: NotificationCenter

    init(center: NotificationCenter = .default) {
        self.center = center
    }

    func deliver(_ tap: NotificationTap) {
        pending = tap
        center.post(name: .acpcodeOpenDeepLink, object: nil)
    }

    /// The waiting tap, once.
    func take() -> NotificationTap? {
        defer { pending = nil }
        return pending
    }
}
