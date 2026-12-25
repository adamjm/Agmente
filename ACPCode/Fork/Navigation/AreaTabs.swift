import Foundation
import ACPClient

/// The three tabs of the bottom bar (D-156). Code and Projects keep their own screen; Productivity always opens
/// on Today. The bar shows only for a gateway server.
enum AreaTab: String, CaseIterable, Hashable {
    case code
    case projects
    case productivity

    var title: String {
        switch self {
        case .code: return "Code"
        case .projects: return "Projects"
        case .productivity: return "Productivity"
        }
    }

    var glyph: String {
        switch self {
        case .code: return "chevron.left.forwardslash.chevron.right"
        case .projects: return "folder"
        case .productivity: return "sun.max"
        }
    }
}

/// Rules of the tab bar that need no state. A session belongs to the tab of its project (D-156 section 3).
enum AreaTabs {
    /// The tabs a gateway server shows. Productivity needs the workspace.
    static func visible(hasProductivity: Bool) -> [AreaTab] {
        hasProductivity ? [.code, .projects, .productivity] : [.code, .projects]
    }

    /// The tabs for a gateway server whose Productivity state is known (28.3). On shows all three. Off shows the
    /// tab unless this device hid it for that server. Unknown (an older gateway) shows none of the workspace.
    static func visible(productivity: GatewayProductivityState, hidden: Bool) -> [AreaTab] {
        switch productivity {
        case .on: return [.code, .projects, .productivity]
        case .off: return hidden ? [.code, .projects] : [.code, .projects, .productivity]
        case .unknown: return [.code, .projects]
        }
    }

    private static let hiddenKey = "acpcode.productivityTabHidden"

    /// Whether this device hid the Productivity tab of a server while Productivity is off (28.3).
    static func isProductivityHidden(serverId: UUID, in defaults: UserDefaults) -> Bool {
        (defaults.stringArray(forKey: hiddenKey) ?? []).contains(serverId.uuidString)
    }

    static func setProductivityHidden(_ hidden: Bool, serverId: UUID, in defaults: UserDefaults) {
        var ids = defaults.stringArray(forKey: hiddenKey) ?? []
        ids.removeAll { $0 == serverId.uuidString }
        if hidden { ids.append(serverId.uuidString) }
        defaults.set(ids, forKey: hiddenKey)
    }

    /// Forgets the choice of a removed server. `ProductivityCache.forgetServer` calls this.
    static func forgetProductivityHidden(serverId: UUID, in defaults: UserDefaults) {
        setProductivityHidden(false, serverId: serverId, in: defaults)
    }

    /// The tab a session opened from a link, a notification or the drawer belongs to.
    static func owner(isWorkspaceSession: Bool) -> AreaTab {
        isWorkspaceSession ? .productivity : .code
    }

    private static let storageKey = "acpcode.areaTab"

    /// The tab this device last had selected (D-156). Code when nothing readable is stored.
    static func stored(in defaults: UserDefaults) -> AreaTab {
        defaults.string(forKey: storageKey).flatMap(AreaTab.init(rawValue:)) ?? .code
    }

    static func store(_ tab: AreaTab, in defaults: UserDefaults) {
        defaults.set(tab.rawValue, forKey: storageKey)
    }

    static func accessibilityLabel(_ tab: AreaTab, waiting: Int) -> String {
        waiting > 0 ? "\(tab.title), \(waiting) waiting" : tab.title
    }
}

/// Which tab is selected and the main-area path each tab left. `Element` is the navigation destination.
/// Everything here is a value, so the rules are tested without a view (PLAN 16.1).
struct AreaTabModel<Element: Hashable> {
    private(set) var selected: AreaTab = .code
    private var saved: [AreaTab: [Element]] = [:]

    /// The selected tab if it is still shown, else Code (a gateway that lost its workspace).
    func effective(visible: [AreaTab]) -> AreaTab {
        visible.contains(selected) ? selected : .code
    }

    /// Selects a tab and returns the path the main area shows. Tapping the selected tab returns to its root.
    /// A tab that is not shown is ignored, and the current path stays. Productivity always starts at Today.
    mutating func select(_ tab: AreaTab, current: [Element], visible: [AreaTab]) -> [Element] {
        guard visible.contains(tab) else { return current }
        let here = effective(visible: visible) // a hidden selected tab shows as Code, so the path is Code's
        if tab == here {
            selected = tab
            saved[tab] = nil
            return []
        }
        saved[here] = current
        selected = tab
        if tab == .productivity {
            saved[tab] = nil
            return []
        }
        return saved.removeValue(forKey: tab) ?? []
    }

    /// The app's active session changed: a new session, a reconnect, a restore or a removal. It never selects
    /// another tab (T-84). Returns the path the selected tab now shows, or nil when the main area stays as it is.
    ///
    /// - `old`, `new`: the destinations of the previous and the new session, nil for none.
    /// - `owner`: the tab of the new session's project.
    /// - `startedByPerson`: the new session is one the person has just asked for.
    /// - `keeping`: entries that stay under a session, such as a project screen.
    mutating func sessionChanged(
        current: [Element],
        old: Element?,
        new: Element?,
        owner: AreaTab,
        startedByPerson: Bool,
        visible: [AreaTab],
        keeping: (Element) -> Bool
    ) -> [Element]? {
        guard let new else {
            guard let old else { return nil }
            for (tab, path) in saved { saved[tab] = Self.path(path, without: old) }
            return Self.path(current, without: old)
        }
        if current.last == new { return current }

        let here = effective(visible: visible)
        // A project screen in Projects can hold a code session.
        let fits = owner == here || (here == .projects && owner == .code)
        let replacesShown = old != nil && current.last == old
        // A restore fills an empty root of its own tab. Productivity's root is Today, which it keeps.
        let fillsRoot = current.isEmpty && owner == here && here != .productivity
        if fits && (replacesShown || startedByPerson || fillsRoot) {
            return current.filter(keeping) + [new]
        }

        if owner != here && owner != .productivity {
            let path = saved[owner] ?? []
            if path.isEmpty || (old != nil && path.last == old) {
                saved[owner] = path.filter(keeping) + [new]
            }
        }
        return nil
    }

    /// A placeholder session got its real id: the tabs that were showing it show the real one.
    mutating func replaceSaved(_ old: Element, with new: Element) {
        for (tab, path) in saved {
            saved[tab] = path.map { $0 == old ? new : $0 }
        }
    }

    /// The lists have loaded and some sessions turn out to belong to the workspace, after they were filed under
    /// Code (a cold-launch restore or a notification tap). If Code is showing one, the Productivity tab is
    /// selected and the screen stays. Code's saved path loses them in every case.
    mutating func refile(current: [Element], isProductivity: (Element) -> Bool, visible: [AreaTab]) {
        guard visible.contains(.productivity) else { return }
        if let path = saved[.code], let index = path.firstIndex(where: isProductivity) {
            saved[.code] = Array(path.prefix(index))
        }
        if effective(visible: visible) == .code, let shown = current.last, isProductivity(shown) {
            saved[.code] = nil
            selected = .productivity
        }
    }

    private static func path(_ path: [Element], without element: Element) -> [Element] {
        guard let index = path.firstIndex(of: element) else { return path }
        return Array(path.prefix(index))
    }

    /// Back to the start: Code selected, nothing saved. Used when the server changes.
    mutating func reset() {
        selected = .code
        saved = [:]
    }
}
