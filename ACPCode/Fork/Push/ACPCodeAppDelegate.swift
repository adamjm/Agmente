#if os(iOS)
import UIKit
import UserNotifications

/// Forwards Apple's registration callbacks to `PushRegistration`, and turns a tap on a notification
/// into a deep link for the session it names.
final class ACPCodeAppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    func application(_ application: UIApplication, didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        // D-111: the approval category has no actions. Answering stays in the app (D-009). Set once, here.
        UNUserNotificationCenter.current().setNotificationCategories([
            UNNotificationCategory(identifier: ApprovalLocalNotifier.categoryIdentifier, actions: [], intentIdentifiers: [], options: []),
        ])
        Task { @MainActor in await PushRegistration.shared.refreshStatus() }
        Task { @MainActor in ApprovalLiveActivityCoordinator.installAnswerRouter() } // Once and Deny intents (la-decision)
        return true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
        Task { @MainActor in PushRegistration.shared.didRegister(deviceToken: deviceToken) }
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
        Task { @MainActor in PushRegistration.shared.didFailToRegister(error) }
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        let userInfo = response.notification.request.content.userInfo
        guard let tap = NotificationTap.from(userInfo: userInfo) else { return }
        await NotificationTapInbox.shared.deliver(tap)
    }
}
#endif
