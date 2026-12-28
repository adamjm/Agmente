import Foundation
import ACPClient

/// What the agenda screens make of the gateway's answers (simplify-build-plan 6, D-180). Pure: no connection and no
/// clock, so the rules are tested by feeding values in.
enum AgendaSourceRules {
    /// How long "Undo" stays after a finished task.
    static let undoSeconds: UInt64 = 8

    /// The small name of the gateway's own task list, shown only when a server's tasks are on the same screen.
    static let ownListName = "Gateway list"

    /// Tasks can be added and finished when the gateway can add one (its own list counts), has something mapped, or
    /// lists tasks. An older gateway with nothing mapped says none of these.
    static func tasksReady(configured: Bool, canAddTask: Bool, hasTasks: Bool) -> Bool {
        configured || canAddTask || hasTasks
    }

    /// A task of the gateway's own list, by its id ("serverId/itemId").
    static func isOwnTask(_ id: String) -> Bool {
        id.hasPrefix(gatewayOwnListServerId + "/")
    }
}
