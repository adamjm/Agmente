import SwiftUI
import ACPClient

private let healthyGreen = ForkColor.tone(.ok)

struct ContentView: View {
    @Environment(\.colorScheme) private var colorScheme
    /// The process-wide model (see ForkProcessModel). It is created at launch, so the view never makes a second one.
    @StateObject private var model: AppViewModel
    @State private var addServerSheet: AddServerSheet?
    @State private var showingSettings = false
    @State private var showingMCPServers = false // the Tools screen, opened from the More menu (simplify 4.2)
    @State private var navigationPath: [NavigationDestination] = []
    @State private var splitSelection: NavigationDestination?
    /// iOS only (D-109): the session drawer. It starts open, so the session list is the first thing shown.
    @State private var drawerOpen = true
    /// iPad at regular width: the session list is a column, so there is no menu button.
    @State private var sidebarPinned = false
    @State private var serverToDelete: ACPServerConfiguration?
    @State private var serverToEdit: ACPServerConfiguration?
    @State private var previousServerId: UUID?
    @State private var deepLinkNotice: String?
    /// A productivity link that waits for the server's `initialize` answer (a cold launch from a push).
    @State private var pendingProductivityLink: DeepLink.ProductivityLink?
    /// Which half of the app the drawer shows, and the productivity counts (D-152).
    @StateObject private var areaModel = ProductivityAreaModel()
    /// The bottom tab bar (D-156): the selected tab and the main-area path each tab left.
    @State private var tabs = AreaTabModel<NavigationDestination>()
    /// The tab this device had last, applied once the gateway is known. A person's navigation cancels it.
    @State private var storedTab: AreaTab? = AreaTabs.stored(in: .standard)
    /// Workspace sessions seen on this server. The lists empty on a reconnect; this does not.
    @State private var workspaceSessionIds: Set<String> = []
    /// The placeholder of a session being created, until it gets its real id.
    @State private var placeholderSessionId: String?
    /// The software keyboard is up: the tab bar is hidden (T-85).
    @State private var keyboardShown = false
    /// The New session sheet is owned here, so the Code root in the main area can open it too.
    @State private var showingNewSessionSheet = false
    /// The builder start waiting for the New Session sheet (plan 25.2). Cleared when the sheet closes.
    @State private var builderRequest: BuilderHandoff.Request?
    @State private var customWorkingDirectory = ""
    @Environment(\.scenePhase) private var scenePhase

    init() {
        _model = StateObject(wrappedValue: ForkProcessModel.shared)
    }

    /// Opens the session a link or a tapped notification names. A link only navigates (D-041): it never
    /// sends a prompt, answers an approval or changes a setting.
    private func handleDeepLink(_ url: URL) {
        pendingProductivityLink = nil // the newest link wins
        storedTab = nil
        if DeepLink.isPairingCodeLink(url) {
            deepLinkNotice = DeepLink.pairingLinkNotice
            return
        }
        switch model.resolveDeepLink(url) {
        case .open(let sessionId):
            openLinkedSession(sessionId)
        case .productivity(let link):
            openLinkedProductivityPage(link.page)
        case .productivityPending(let link):
            pendingProductivityLink = link
        case .productivityUnavailable:
            deepLinkNotice = Self.productivityUnavailableNotice
        case .unknownServer:
            deepLinkNotice = "That link is for a server this device does not have."
        case .invalid:
            deepLinkNotice = "That link could not be read."
        }
    }

    private static let productivityUnavailableNotice = "That page is not set up on the selected server."

    /// The server has now said whether it has the workspace: opens or refuses the waiting link.
    private func finishPendingProductivityLink(_ readiness: ProductivityReadiness) {
        guard let link = pendingProductivityLink, readiness != .unknown else { return }
        pendingProductivityLink = nil
        if readiness == .available {
            openLinkedProductivityPage(link.page)
        } else {
            deepLinkNotice = Self.productivityUnavailableNotice
        }
    }

#if os(iOS)
    private func openTappedNotification() {
        switch NotificationTapInbox.shared.take() {
        case .session(let sessionId):
            pendingProductivityLink = nil
            storedTab = nil
            openLinkedSession(sessionId)
        case .link(let url):
            handleDeepLink(url)
        case nil:
            break
        }
    }
#endif

    /// Shows a productivity page (Approvals or Routines) in the productivity area. Navigation only (D-041).
    private func openLinkedProductivityPage(_ page: ProductivityPage) {
#if os(macOS)
        areaModel.area = .productivity
        splitSelection = .productivity(page)
#else
        selectTab(.productivity)
        navigationPath = [.productivity(page)]
        drawerOpen = false
#endif
    }

    private func openLinkedSession(_ sessionId: String) {
#if os(macOS)
        splitSelection = .session(sessionId)
#else
        let preserved = navigationPath.filter { destination in
            switch destination {
            case .developerLogs, .folderSessions: return true
            default: return false
            }
        }
        selectTab(owningTab(forSession: sessionId))
        navigationPath = preserved + [.session(sessionId)]
        drawerOpen = false
#endif
    }

    private func startupLog(_ message: String) {
        print("[APP][STARTUP] \(message)")
    }

    @ViewBuilder
    private var containerView: some View {
#if os(macOS)
        NavigationSplitView {
            rootContent
                .navigationTitle("")
                .navigationSplitViewColumnWidth(min: 350, ideal: 350)
                .toolbar { toolbarContent }
        } detail: {
            macDetailContent
        }
#else
        // D-109: the session list is a drawer over the main area, which shows the open session or the Projects view.
        SlideOverDrawer(isOpen: $drawerOpen, isPinned: $sidebarPinned) {
            mainStack
                .onChange(of: currentTab) { _, tab in
                    // The selected tab decides the drawer's content (D-156).
                    areaModel.area = tab == .productivity ? .productivity : .code
                }
        } drawer: {
            NavigationStack {
                rootContent
                    .navigationTitle("")
                    .navigationBarTitleDisplayMode(.inline)
                    .toolbar { toolbarContent }
            }
        }
#endif
    }

    var body: some View {
        containerView
        .sheet(item: $addServerSheet, content: addServerSheet)
        .sheet(item: $serverToEdit, content: editServerSheet)
        .background(ElicitationSheetHost(inbox: model.gatewayElicitations)) // FR-44, PLAN 6C.3
        .sheet(isPresented: $showingSettings, content: settingsSheet)
        .safeAreaInset(edge: .top) {
            // FR-92 / connection refused: the person fixes the token, then connects again (D-165 follow-up).
            if ConnectionRefusalCopy.shows(model.connectionState) {
                ConnectionRefusalBanner(onRetry: { model.connect() }, onEdit: { showingSettings = true })
            }
        }
        .sheet(isPresented: $showingMCPServers) {
            NavigationStack {
                Group {
                    if let service = model.toolsService() {
                        ToolsView(service: service, serverId: model.selectedServerId,
                                  toolChoiceSupported: MCPEntryPoint.supportsToolChoice(model.selectedServerViewModel?.gatewayInfo),
                                  clientProvider: { [weak model] in model?.selectedGatewayClient() })
                            // Its models belong to one server: another selection must build the screen again.
                            .id(model.selectedServerId)
                    } else {
                        Text("Connect to the gateway first.").foregroundStyle(ForkColor.textSecondary)
                    }
                }
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        Button("Done") { showingMCPServers = false }
                    }
                }
            }
        }
#if os(iOS)
        .modifier(KeyboardShownTracker(shown: $keyboardShown))
#endif
        .sheet(isPresented: $showingNewSessionSheet, onDismiss: { builderRequest = nil }) {
            newSessionSheetContent
        }
        .onReceive(NotificationCenter.default.publisher(for: BuilderHandoff.openRoutine)) { _ in
            // From an agent's coding session: the Routines screen takes the routine when it appears.
            if selectedProductivityPage != .routines { openFromDrawer(.productivity(.routines)) }
        }
        .onReceive(NotificationCenter.default.publisher(for: BuilderHandoff.openSession)) { _ in
            // The builder made an agent folder. The first scene to take the request opens the sheet, once, and only
            // when the request was made on the server now selected.
            guard let request = BuilderHandoff.takeOpenRequest(), request.serverId == model.selectedServerId else { return }
            builderRequest = request
            Task {
                await gatewayHome.refresh()
                gatewayHome.select(projectId: request.projectId)
                showingNewSessionSheet = true
            }
        }
        .onChange(of: scenePhase) { _, newPhase in
            startupLog("scenePhase changed to \(String(describing: newPhase))")
            ApprovalLiveActivityCoordinator.shared.setForeground(newPhase == .active)
            // Automatic reconnection runs only in the foreground (goals plan 23.5, part E).
            ACPClientManager.isAppActive = newPhase == .active
            if newPhase == .active {
                model.resumeConnectionIfNeeded()
            } else {
                model.flushChatPersistence() // a pending coalesced chat write must not be lost to a suspend or kill
            }
        }
        .onAppear {
            // onChange does not fire for the phase the app launches in, so set it here (la-decision).
            ApprovalLiveActivityCoordinator.shared.setForeground(scenePhase == .active)
        }
        .onChange(of: model.selectedServerId) { oldServerId, newServerId in
            // Track server changes to prevent auto-navigation on server switch.
            // We skip one session ID change after a server switch to avoid
            // navigating to a pre-existing session on the new server.
            if oldServerId != newServerId {
                previousServerId = oldServerId
                pendingProductivityLink = nil // it was about the other server
                // Its project, approval and text were chosen for the other server.
                showingNewSessionSheet = false
                tabs.reset()
                AreaTabs.store(.code, in: .standard)
                storedTab = nil
                workspaceSessionIds = []
                placeholderSessionId = nil
#if !os(macOS)
                // Screens of the other server's projects do not carry over.
                navigationPath.removeAll { destination in
                    switch destination {
                    case .projectDetail, .productivity: return true
                    default: return false
                    }
                }
#endif
            }
        }
        .onChange(of: model.serverSessionId) { oldValue, newValue in
#if os(macOS)
            if newValue.isEmpty {
                splitSelection = nil
            } else {
                splitSelection = .session(newValue)
            }
#else
            // Skip auto-navigation only if:
            // 1. We just switched servers (previousServerId differs from current)
            // 2. AND the new server already had a session (oldValue was empty, newValue is pre-existing)
            //
            // DO navigate when:
            // - Creating a NEW session (regardless of server switch state)
            // - Initial app launch
            if previousServerId != nil && previousServerId != model.selectedServerId {
                // We just switched servers. Check if this is a pre-existing session
                // vs a newly created one. For newly created sessions, oldValue would
                // have been "" (empty) just before the session was created.
                // For pre-existing sessions on server switch, both old and new
                // could be the previously stored session ID.
                previousServerId = model.selectedServerId
                
                // If oldValue was empty and newValue is non-empty, this is a new session
                // creation that happened right after server switch - we should navigate.
                // Otherwise, it's the server switch revealing an existing session - skip.
                if !oldValue.isEmpty {
                    return
                }
            }

            showSessionChange(from: oldValue, to: newValue)
#endif
        }
        .onAppear {
            startupLog(
                "ContentView.onAppear selectedServerId=\(model.selectedServerId?.uuidString ?? "nil") sessionId=\(model.serverSessionId)"
            )
#if os(macOS)
            let sessionId = model.serverSessionId
            if !sessionId.isEmpty {
                splitSelection = .session(sessionId)
            }
#else
            // Auto-navigate to last session on app launch (previousServerId is nil initially)
            let sessionId = model.serverSessionId
            if !sessionId.isEmpty {
                openLinkedSession(sessionId)
            }
            // After the restore above, so a tap that launched the app is not overwritten by it.
            openTappedNotification()
#endif
        }
#if !os(macOS)
        .onChange(of: visibleTabs, initial: true) { _, _ in restoreStoredTab() }
        .onChange(of: liveWorkspaceSessionIds, initial: true) { _, ids in fileWorkspaceSessions(ids) }
#endif
        .onChange(of: model.selectedProductivityReadiness) { _, readiness in
            finishPendingProductivityLink(readiness)
        }
        // Productivity turned on: the tab comes back by itself, and Today shows (28.3).
        .onChange(of: model.selectedGatewayProductivityState) { _, state in
            if state == .on { model.setSelectedProductivityTabHidden(false) }
        }
        // A server that never answers must not move the person much later.
        .task(id: pendingProductivityLink) {
            guard pendingProductivityLink != nil else { return }
            try? await Task.sleep(for: .seconds(30))
            guard !Task.isCancelled else { return }
            pendingProductivityLink = nil
            deepLinkNotice = "The server did not answer, so the page was not opened."
        }
        .onOpenURL { handleDeepLink($0) }
#if os(iOS)
        .onReceive(NotificationCenter.default.publisher(for: .acpcodeOpenDeepLink)) { _ in
            openTappedNotification()
        }
#endif
        .alert("Link not opened", isPresented: .init(
            get: { deepLinkNotice != nil },
            set: { if !$0 { deepLinkNotice = nil } }
        )) {
            Button("OK", role: .cancel) { deepLinkNotice = nil }
        } message: {
            Text(deepLinkNotice ?? "")
        }
        .alert("Session not created", isPresented: .init(
            get: { model.selectedServerViewModel?.sessionCreateError != nil },
            set: { if !$0 { model.selectedServerViewModel?.dismissSessionCreateError() } }
        )) {
#if canImport(UIKit)
            if let text = model.selectedServerViewModel?.unsentFirstMessage {
                Button("Copy message") {
                    UIPasteboard.general.string = text
                    model.selectedServerViewModel?.dismissSessionCreateError()
                }
            }
#endif
            Button("OK", role: .cancel) { model.selectedServerViewModel?.dismissSessionCreateError() }
        } message: {
            let error = model.selectedServerViewModel?.sessionCreateError ?? ""
            Text(model.selectedServerViewModel?.unsentFirstMessage == nil ? error : "\(error)\n\nYour message was not sent.")
        }
        .alert("Delete Server", isPresented: .init(
            get: { serverToDelete != nil },
            set: { if !$0 { serverToDelete = nil } }
        )) {
            Button("Cancel", role: .cancel) {
                serverToDelete = nil
            }
            Button("Delete", role: .destructive) {
                if let server = serverToDelete {
                    model.deleteServer(server.id)
                    serverToDelete = nil
                }
            }
        } message: {
            if let server = serverToDelete {
                Text("Are you sure you want to delete \"\(server.name)\"? This will remove all cached sessions for this server.")
            }
        }
    }
}

private extension ContentView {
    var gatewayHome: GatewayHomeModel { model.gatewayHome }
    var isGatewayHome: Bool { model.selectedServerIsGatewayHome }
    var workspaceIds: Set<String> { AreaRules.workspaceIds(gatewayHome.projects) }
    /// A gateway server shows the three tabs (or two while Productivity is unknown or hidden here); any other server
    /// shows none (28.3).
    var visibleTabs: [AreaTab] {
        isGatewayHome ? AreaTabs.visible(productivity: model.selectedGatewayProductivityState, hidden: model.selectedProductivityTabHidden) : [.code]
    }
    var currentTab: AreaTab { tabs.effective(visible: visibleTabs) }
    /// The tab bar is how this server's areas are switched. Never on macOS, where the drawer segment stays.
    var usesTabBar: Bool {
#if os(macOS)
        return false
#else
        return isGatewayHome
#endif
    }

    /// The bar is hidden while the keyboard is up (T-85).
    var tabBarShown: Bool { usesTabBar && !keyboardShown }

    var liveWorkspaceSessionIds: Set<String> {
        let workspace = workspaceIds
        return Set(gatewayHome.sessions.filter { workspace.contains($0.projectId) }.map(\.sessionId))
    }

    func isWorkspaceSession(_ sessionId: String) -> Bool {
        workspaceSessionIds.contains(sessionId) || liveWorkspaceSessionIds.contains(sessionId)
    }

    func owningTab(forSession sessionId: String) -> AreaTab {
        AreaTabs.owner(isWorkspaceSession: isWorkspaceSession(sessionId))
    }

    /// Selects a tab. The main area then shows the path that tab left (D-156).
    func selectTab(_ tab: AreaTab) {
        navigationPath = tabs.select(tab, current: navigationPath, visible: visibleTabs)
        if usesTabBar { AreaTabs.store(tabs.selected, in: .standard) }
    }

#if !os(macOS)
    /// The person's tap on the bar.
    func tapTab(_ tab: AreaTab) {
        storedTab = nil
        pendingProductivityLink = nil // the person chose: a late answer must not move them
        selectTab(tab)
    }

    /// Cold launch: the tab this device had last. The session restored meanwhile stays with Code.
    func restoreStoredTab() {
        guard isGatewayHome, let tab = storedTab else { return }
        storedTab = nil
        guard tab != currentTab, visibleTabs.contains(tab) else { return }
        selectTab(tab)
        drawerOpen = false
    }

    /// The lists say which sessions are workspace sessions: one restored under Code moves to Productivity.
    func fileWorkspaceSessions(_ ids: Set<String>) {
        guard !ids.isEmpty else { return }
        workspaceSessionIds.formUnion(ids)
        tabs.refile(
            current: navigationPath,
            isProductivity: { destination in
                if case .session(let id) = destination { return ids.contains(id) }
                return false
            },
            visible: visibleTabs
        )
    }

    /// The app's active session changed (D-109, D-156). The person is never moved to another tab.
    private func showSessionChange(from oldValue: String, to newValue: String) {
        let old: NavigationDestination? = oldValue.isEmpty ? nil : .session(oldValue)
        let new: NavigationDestination? = newValue.isEmpty ? nil : .session(newValue)
        let isPlaceholder = !newValue.isEmpty && model.serverIsPendingSession
        // The placeholder left the list: this change is its real id, not a switch to another session.
        if let placeholder = placeholderSessionId, placeholder == oldValue, !isPlaceholder,
           !model.serverSessionSummaries.contains(where: { $0.id == placeholder }), let old, let new {
            tabs.replaceSaved(old, with: new)
        }
        placeholderSessionId = isPlaceholder ? newValue : nil

        // Without the tabs (a plain server), the session is shown as it always was.
        let path = tabs.sessionChanged(
            current: navigationPath,
            old: old,
            new: new,
            owner: isGatewayHome ? owningTab(forSession: newValue) : .code,
            startedByPerson: isPlaceholder || !isGatewayHome,
            visible: visibleTabs,
            keeping: { destination in
                switch destination {
                case .developerLogs, .folderSessions, .projectDetail: return true
                default: return false
                }
            }
        )
        guard let path else { return }
        if navigationPath != path { navigationPath = path }
        if new != nil { drawerOpen = false } // D-109: a session shown by the app closes the drawer
    }
#endif

    /// What needs the person in each tab: code approvals in Code, workspace approvals and proposals in Productivity.
    func waitingCount(_ tab: AreaTab) -> Int {
        switch tab {
        case .code:
            return AreaRules.codeApprovalCount(model.gatewayApprovals.approvals.map(\.projectId), workspace: workspaceIds)
        case .productivity:
            return AreaRules.workspaceApprovalCount(model.gatewayApprovals.approvals.map(\.projectId), workspace: workspaceIds)
                + (areaModel.pendingProposals ?? 0)
        case .projects:
            return 0
        }
    }

#if !os(macOS)
    var areaTabBar: some View {
        AreaTabBar(tabs: visibleTabs, selected: currentTab, waiting: waitingCount, onSelect: tapTab)
    }
#endif

    func startNewSession() {
        guard model.connectionState == .connected else { return }
        if model.selectedServerIsGatewayHome {
            showingNewSessionSheet = true
        } else {
            model.sendNewSession()
        }
    }

    /// The custom working directory option of the New session menu.
    func openCustomDirectorySheet() {
        guard model.connectionState == .connected else { return }
        customWorkingDirectory = model.workingDirectory
        showingNewSessionSheet = true
    }

    /// The New session sheet (moved from the session list, so the Code root can open it too).
    @ViewBuilder
    var newSessionSheetContent: some View {
        if model.selectedServerIsGatewayHome {
            // A gateway server picks a project, not a path (FR-26).
            GatewayNewSessionSheet(
                projects: AreaRules.codeProjects(gatewayHome.projects),
                initialSelection: gatewayHome.selectedProjectId,
                blankWorkingDirectory: model.defaultWorkingDirectory.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
                mcpClient: { [weak model] in model?.selectedGatewayClient() },
                runners: model.selectedGatewayInfo?.runners ?? [],
                defaultRunner: model.selectedGatewayInfo?.defaultRunner,
                controlOffer: { [weak model] runner in
                    guard let serverId = model?.selectedServerId else { return nil }
                    return RunnerControlMemory.offer(serverId: serverId, runnerId: runner)
                },
                preparedMessageProjectId: builderRequest.flatMap { $0.serverId == model.selectedServerId ? $0.projectId : nil },
                onCancel: { showingNewSessionSheet = false },
                onCreate: { project, mcpIDs, choice in
                    // The message belongs to the Agents project. It is kept while the sheet is open, so a start that
                    // failed can be tried again.
                    let builderMessage = builderRequest
                        .flatMap { $0.projectId == project.id && $0.serverId == model.selectedServerId ? $0 : nil }
                        .map { PendingBuilderMessage(text: $0.firstMessage, slug: $0.slug, serverId: $0.serverId) }
                    // The person asked for a coding session: show it, also when they started in Productivity (D-156).
                    if currentTab == .productivity { selectTab(.code) }
                    let message = await model.startGatewaySession(in: project, mcpIDs: mcpIDs, choice: choice, initialMessage: builderMessage)
                    if message == nil { showingNewSessionSheet = false }
                    return message
                }
            )
        } else {
            NewSessionSheet(
                workingDirectory: $customWorkingDirectory,
                usedWorkingDirectories: model.usedWorkingDirectoryHistory,
                onCancel: { showingNewSessionSheet = false },
                onCreate: {
                    model.sendNewSession(workingDirectory: customWorkingDirectory)
                    showingNewSessionSheet = false
                }
            )
        }
    }

    func sessionTitle(for sessionId: String) -> String {
        model.serverSessionSummaries.first(where: { $0.id == sessionId })?.title ?? "Session"
    }

    @ViewBuilder
    var rootContent: some View {
        if model.selectedServerId == nil {
            SessionPlaceholderView(onAddServer: { addServerSheet = .acp })
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .padding()
                .background(ForkColor.page)
                .ignoresSafeArea()
        } else {
            VStack(spacing: 0) {
                SessionListPage(
                    model: model,
                    areaModel: areaModel,
                    splitSelection: $splitSelection,
                    selectedPage: selectedProductivityPage,
                    onOpen: openFromDrawer,
                    onOpenProjects: openProjectsFromDrawer,
                    onOpenLink: { handleDeepLink($0) },
                    onOpenSettings: { showingSettings = true },
                    usesTabBar: usesTabBar,
                    onNewSession: startNewSession,
                    onCustomDirectory: openCustomDirectorySheet
                )
                .readableColumn()
#if !os(macOS)
                // D-156: beside the fixed column the tabs sit at its foot. On a phone they sit under the main area.
                if tabBarShown && sidebarPinned { areaTabBar }
#endif
            }
        }
    }

#if !os(macOS)
    /// iOS main area (D-109): the open session, or the root. `navigationPath` decides what shows.
    var mainStack: some View {
        VStack(spacing: 0) {
            NavigationStack(path: $navigationPath) {
                mainRoot
                    .toolbar {
                        DrawerMenuItem(isHidden: sidebarPinned, openDrawer: { drawerOpen = true })
                        // Beside the column these would be a second copy of its server picker and menu.
                        if !sidebarPinned {
                            toolbarContent
                        }
                    }
                    .navigationDestination(for: NavigationDestination.self, destination: destinationView)
            }
            if tabBarShown && !sidebarPinned { areaTabBar }
        }
    }

    /// The root of the iOS main area for the selected tab (D-156). A gateway server always has the tab bar.
    @ViewBuilder
    var mainRoot: some View {
        if isGatewayHome {
            switch currentTab {
            case .productivity:
                // Productivity always opens on Today (D-156). While it is off, the setup screen is the root (28.3).
                if model.selectedGatewayProductivityState == .off {
                    ProductivitySetupView(
                        state: model.selectedGatewayProductivityState,
                        hidden: model.selectedProductivityTabHidden,
                        checkAgain: { await model.checkProductivityAgain() },
                        setHidden: { hidden in
                            model.setSelectedProductivityTabHidden(hidden)
                            if hidden { tapTab(.code) }
                        }
                    )
                    .navigationTitle(ProductivitySetupModel.title)
                    .navigationBarTitleDisplayMode(.inline)
                } else {
                    productivityView(.today)
                }
            case .projects:
                projectsRoot
            case .code:
                // Beside the column the main area shows no session, so the list is not repeated here.
                if sidebarPinned {
                    NoSessionOpenView(onOpenDrawer: nil)
                        .navigationTitle("")
                        .navigationBarTitleDisplayMode(.inline)
                } else {
                    CodeSessionsView(
                        home: model.gatewayHome,
                        approvals: model.gatewayApprovals,
                        isConnected: model.connectionState == .connected,
                        actions: model.gatewaySessionActions,
                        serverColour: ServerColour.color(index: model.selectedServerId.map { model.serverColourIndex($0) } ?? 0),
                        runners: model.selectedGatewayInfo?.runners ?? [],
                        workspaceIds: workspaceIds,
                        productivityService: model.productivityService(),
                        onNewSession: startNewSession,
                        onCustomDirectory: openCustomDirectorySheet,
                        onOpen: { openFromDrawer(.session($0)) }
                    )
                    .navigationTitle("Code")
                    .navigationBarTitleDisplayMode(.inline)
                }
            }
        } else {
            NoSessionOpenView(onOpenDrawer: sidebarPinned ? nil : { drawerOpen = true })
                .navigationTitle("")
                .navigationBarTitleDisplayMode(.inline)
        }
    }

    /// The Projects tab's root (also the Projects row's destination).
    @ViewBuilder
    private var projectsRoot: some View {
        ProjectsView(
            home: model.gatewayHome,
            isConnected: model.connectionState == .connected,
            clientProvider: { [weak model] in model?.selectedGatewayClient() },
            connectionScheme: model.servers.first(where: { $0.id == model.selectedServerId })?.scheme ?? "wss",
            runners: model.selectedGatewayInfo?.runners ?? [],
            defaultRunner: model.selectedGatewayInfo?.defaultRunner,
            onOpenProject: { projectId in navigationPath.append(.projectDetail(projectId)) }
        )
    }

#endif

    /// A row or button in the drawer shows its destination in the main area and closes the drawer (D-109).
    func openFromDrawer(_ destination: NavigationDestination) {
        pendingProductivityLink = nil
        storedTab = nil
        switch destination {
        case .session(let sessionId):
            selectTab(owningTab(forSession: sessionId))
        case .productivity:
            selectTab(.productivity)
        default:
            break
        }
        navigationPath = [destination]
        drawerOpen = false
    }

    /// The drawer's Projects row (D-109): the Projects view is the root of the main area, in its tab (D-156).
    func openProjectsFromDrawer() {
        pendingProductivityLink = nil
        storedTab = nil
        if usesTabBar { selectTab(.projects) }
        navigationPath = []
        drawerOpen = false
    }

    /// Starts a session in a project from the project screen, as the gateway's new-session sheet does (FR-26).
    func startSession(in project: GatewayProject, mcpIDs: [String]?, choice: GatewayNewSessionChoice) async -> String? {
        await model.startGatewaySession(in: project, mcpIDs: mcpIDs, choice: choice)
    }

    /// The productivity screen in the main area, so the drawer can mark its row.
    var selectedProductivityPage: ProductivityPage? {
#if os(macOS)
        let current = splitSelection
#else
        let current = navigationPath.first
#endif
        if case .productivity(let page) = current { return page }
        if current == nil && currentTab == .productivity { return .today }
        return nil
    }

    /// The gateway's file source for "Files from this run", on a gateway that lists `files2` (FR-87).
    func runFileSourceProvider() -> ProjectFileSourceProvider? {
        guard model.selectedGatewayInfo?.supports("files2") == true else { return nil }
        return { [weak model] in model?.selectedGatewayClient() }
    }

    @ViewBuilder
    func productivityView(_ page: ProductivityPage) -> some View {
        if [.today, .upcoming, .tasks].contains(page), let agenda = model.agendaScreens() {
            agendaView(page, service: agenda.service).id(agenda.key)
        } else if let service = model.productivityService() {
            switch page {
            case .today, .upcoming, .tasks:
                agendaView(page, service: service)
            case .approvals:
                ApprovalsInboxView(inbox: model.gatewayApprovals,
                                   projects: model.gatewayHome.projects, sessions: model.gatewayHome.sessions,
                                   service: service)
            case .routines:
                RoutinesView(service: service, openSession: { openFromDrawer(.session($0)) },
                             fileSource: runFileSourceProvider())
            case .tools:
                ToolsView(service: service, serverId: model.selectedServerId,
                          toolChoiceSupported: MCPEntryPoint.supportsToolChoice(model.selectedServerViewModel?.gatewayInfo),
                          clientProvider: { [weak model] in model?.selectedGatewayClient() })
                    .id(model.selectedServerId)
            case .newSession:
                NewAssistantSessionView(service: service, onStart: openStartedSession)
            }
        } else {
            Text("The productivity workspace is not connected.")
                .font(.footnote)
                .foregroundStyle(ForkColor.textSecondary)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(ForkColor.page)
        }
    }

    /// Today, Upcoming and Tasks keep a copy on the phone and show it while the Mac cannot be reached (6.4).
    @ViewBuilder
    private func agendaView(_ page: ProductivityPage, service: any ProductivityService) -> some View {
        let cache = ProductivityCache(directory: ProductivityCache.defaultDirectory())
        let queue = ProductivityCache.defaultQueueURL(serverId: service.draftScope)
        switch page {
        case .today:
            TodayView(service: service, onStartSession: { openStartedSession($0.sessionId) },
                      cache: cache, serverId: service.draftScope, queueURL: queue,
                      onOpenSession: openStartedSession)
        case .upcoming:
            UpcomingView(service: service, cache: cache, serverId: service.draftScope,
                         onStartSession: { openStartedSession($0.sessionId) }, onOpenSession: openStartedSession)
                .navigationTitle("Upcoming")
        default:
            TasksView(service: service, cache: cache, serverId: service.draftScope, queueURL: queue)
        }
    }

    private func openStartedSession(_ sessionId: String) {
        let serverId = model.selectedServerId
        // These screens only start workspace sessions, so it is filed under Productivity even if the list
        // has not named it yet.
        workspaceSessionIds.insert(sessionId)
        Task {
            await model.gatewayHome.refresh()
            guard model.selectedServerId == serverId else { return }
            openLinkedSession(sessionId)
        }
    }

    @ViewBuilder
    var macDetailContent: some View {
        if let selection = splitSelection {
            destinationView(selection)
        } else {
            SessionPlaceholderView(onAddServer: { addServerSheet = .acp })
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .padding()
                .background(Color(.systemGroupedBackground))
        }
    }

    @ViewBuilder
    func destinationView(_ destination: NavigationDestination) -> some View {
        switch destination {
        case .session(let sessionId):
            let title = sessionTitle(for: sessionId)
            // Phase 1: Open session in .task to avoid side effects in view body,
            // then conditionally render SessionDetailView with the current session's view model.
            // Use .id() to force re-render when session state changes.
            Group {
                if let serverViewModel = model.selectedServerViewModel,
                   serverViewModel.selectedSessionId == sessionId,
                   let sessionViewModel = serverViewModel.currentSessionViewModel {
                    // ACP server
                    SessionDetailView(
                        model: model,
                        serverViewModel: serverViewModel,
                        sessionViewModel: sessionViewModel
                    )
                } else if let codexViewModel = model.selectedCodexServerViewModel,
                          codexViewModel.selectedSessionId == sessionId,
                          let sessionViewModel = codexViewModel.currentSessionViewModel {
                    // Codex server
                    CodexSessionDetailView(
                        model: model,
                        serverViewModel: codexViewModel,
                        sessionViewModel: sessionViewModel
                    )
                } else {
                    // Fallback while session is loading
                    ProgressView("Loading session...")
                }
            }
            .navigationTitle(title)
            // D-113: the top element names the session and the colour of the connection it runs on.
            .toolbar {
                ToolbarItem(placement: .principal) {
                    SessionTopTitle(
                        title: title,
                        serverName: model.currentServerName,
                        colour: ServerColour.color(index: model.selectedServerId.map { model.serverColourIndex($0) } ?? 0),
                        isConnected: model.connectionState == .connected
                    )
                }
            }
            // Force view re-evaluation when session state changes
            .id(model.serverSessionId)
            .task(id: sessionId) {
                model.openSession(sessionId)
            }
            .modifier(DrawerEntryModifier(
                isOnlyEntry: navigationPath == [.session(sessionId)],
                hidesMenu: sidebarPinned,
                openDrawer: { drawerOpen = true }
            ))
        case .productivity(let page):
            productivityView(page)
                .modifier(DrawerEntryModifier(
                    isOnlyEntry: navigationPath == [.productivity(page)],
                    hidesMenu: sidebarPinned,
                    openDrawer: { drawerOpen = true }
                ))
                .onDisappear { Task { await areaModel.refresh(service: model.productivityService()) } }
        case .developerLogs:
            DeveloperLogsView(log: model.serverLog)
#if DEBUG && canImport(UIKit)
        case .testTranscript:
            ChatComponentGalleryView()
                .navigationTitle("Test Transcript")
#endif
        case .projectDetail(let projectId):
            ProjectDetailView(
                home: model.gatewayHome,
                projectId: projectId,
                isConnected: model.connectionState == .connected,
                mcpClient: { [weak model] in model?.selectedGatewayClient() },
                onOpenSession: { sessionId in navigationPath.append(.session(sessionId)) },
                onCreateSession: { project, mcpIDs, choice in await startSession(in: project, mcpIDs: mcpIDs, choice: choice) },
                controlOffer: { [weak model] runner in
                    guard let serverId = model?.selectedServerId else { return nil }
                    return RunnerControlMemory.offer(serverId: serverId, runnerId: runner)
                },
                runners: model.selectedGatewayInfo?.runners ?? [],
                defaultRunner: model.selectedGatewayInfo?.defaultRunner,
                onDeleteSession: { session in
                    model.gatewaySessionActions.requestDelete(sessionId: session.sessionId, title: session.title)
                },
                git: model.gitStore,
                supportsFiles: model.selectedGatewayInfo?.supports("files2") == true
            )
        case .folderSessions(let path, let displayName):
            FolderSessionsView(
                model: model,
                folderPath: path,
                folderDisplayName: displayName,
                splitSelection: $splitSelection
            )
        }
    }

    func addServerSheet(_ sheet: AddServerSheet) -> some View {
        AddServerView(
            initialServerType: sheet.serverType,
            onValidate: { name, scheme, host, token, cfAccessClientId, cfAccessClientSecret, workingDirectory, serverType, security in
                await model.validateServerConfiguration(
                    name: name,
                    scheme: scheme,
                    host: host,
                    token: token,
                    cfAccessClientId: cfAccessClientId,
                    cfAccessClientSecret: cfAccessClientSecret,
                    workingDirectory: workingDirectory,
                    serverType: serverType,
                    security: security
                )
            },
            onInsert: { validated in
                model.addValidatedServer(validated)
            }
        )
    }

    func editServerSheet(_ server: ACPServerConfiguration) -> some View {
        AddServerView(
            editingServer: server,
            onValidate: { name, scheme, host, token, cfAccessClientId, cfAccessClientSecret, workingDirectory, serverType, security in
                await model.validateServerConfiguration(
                    name: name,
                    scheme: scheme,
                    host: host,
                    token: token,
                    cfAccessClientId: cfAccessClientId,
                    cfAccessClientSecret: cfAccessClientSecret,
                    workingDirectory: workingDirectory,
                    serverType: serverType,
                    security: security
                )
            },
            onInsert: { validated in
                model.updateServer(server.id, with: validated)
                return nil
            },
            // D-105: Git credentials are offered only for the gateway this server is connected to.
            gitCredentialsClient: (model.selectedServerId == server.id && model.selectedServerViewModel?.isGatewayServer == true)
                ? { [weak model] in model?.selectedGatewayClient() } : nil,
            gitCredentialsScheme: server.scheme
        )
    }

    func settingsSheet() -> some View {
        SettingsView(model: model)
    }

    @ToolbarContentBuilder
    var toolbarContent: some ToolbarContent {
        ToolbarItem(placement: .principal) {
            // The connection the open session runs on. Switching and adding connections is in Settings (D-113).
            ServerTopChip(
                name: model.currentServerName,
                colour: ServerColour.color(index: model.selectedServerId.map { model.serverColourIndex($0) } ?? 0),
                isConnected: model.connectionState == .connected,
                isConnecting: model.isConnecting
            )
        }
        
        let trailingPlacement: ToolbarItemPlacement = {
#if os(macOS)
            .primaryAction
#else
            .navigationBarTrailing
#endif
        }()
        ToolbarItem(placement: trailingPlacement) {
            Menu {
                Button {
                    showingSettings = true
                } label: {
                    Label("Settings", systemImage: "gear")
                }

                Button {
                    Task { await model.refreshSessions() }
                } label: {
                    Label("Refresh", systemImage: "arrow.clockwise")
                }

                #if DEBUG && canImport(UIKit)
                if model.devModeEnabled {
                    Button {
                        #if os(macOS)
                        splitSelection = .testTranscript
                        #else
                        navigationPath.append(.testTranscript)
                        #endif
                    } label: {
                        Label("Test Transcript", systemImage: "rectangle.on.rectangle.angled")
                    }
                }
                #endif

                Button(action: model.disconnect) {
                    Label("Disconnect", systemImage: "bolt.slash")
                }
                .disabled(model.connectionState == .disconnected)

                if MCPEntryPoint.showsServersRow(isGateway: model.selectedServerViewModel?.isGatewayServer ?? false) {
                    Button {
                        showingMCPServers = true
                    } label: {
                        Label("Tools", systemImage: "puzzlepiece.extension")
                    }
                    .accessibilityIdentifier("gatewayTools")
                }

                if let current = model.servers.first(where: { $0.id == model.selectedServerId }) {
                    Button {
                        serverToEdit = current
                    } label: {
                        Label("Edit Server", systemImage: "pencil")
                    }

                    Button(role: .destructive) {
                        serverToDelete = current
                    } label: {
                        Label("Delete \"\(current.name)\"", systemImage: "trash")
                    }
                }
            } label: {
                Label("More", systemImage: "ellipsis")
            }
            .accessibilityIdentifier("moreMenuButton")
        }
    }
}

private enum AddServerSheet: String, Identifiable {
    case acp
    case codexAppServer

    var id: String { rawValue }

    var serverType: ServerType {
        switch self {
        case .acp:
            return .acp
        case .codexAppServer:
            return .codexAppServer
        }
    }
}

private struct SessionListPage: View {
    @Environment(\.scenePhase) private var scenePhase
    @ObservedObject var model: AppViewModel
    @ObservedObject var areaModel: ProductivityAreaModel
    @Binding var splitSelection: NavigationDestination?
    var selectedPage: ProductivityPage?
    /// iOS (D-109): shows a destination in the main area and closes the drawer.
    var onOpen: (NavigationDestination) -> Void = { _ in }
    /// iOS (D-109): shows the Projects view in the main area and closes the drawer.
    var onOpenProjects: () -> Void = {}
    /// iOS (D-113): opens a session link. A link to another connection selects that connection first.
    var onOpenLink: (URL) -> Void = { _ in }
    /// Opens the Settings sheet from the sidebar's avatar button.
    let onOpenSettings: () -> Void
    /// iOS (D-156): the tab bar switches areas, so the area segment and the waiting bar are not shown, also
    /// while the keyboard hides the bar.
    var usesTabBar: Bool = false
    /// New session and its custom directory open the sheet that ContentView owns.
    var onNewSession: () -> Void = {}
    var onCustomDirectory: () -> Void = {}
    /// Reveals the search field from the header's search button.
    @State private var searchPresented: Bool = false
    @State private var showingProjects: Bool = false
    @State private var pendingProjectScroll: String?
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.openWindow) private var openWindow
    @State private var sessionSearchText: String = ""
    /// Owned by the app model, so `_acpcode/project/state` reaches it (D-102).
    private var gatewayHome: GatewayHomeModel { model.gatewayHome }
    /// The scheme of the selected server's connection (D-105: credentials need wss).
    private var selectedServerScheme: String {
        model.servers.first(where: { $0.id == model.selectedServerId })?.scheme ?? "wss"
    }
    @State private var showingApprovals: Bool = false
    @State private var showingNewProjectSheet: Bool = false // D-091: New project on a gateway server
    @AppStorage("summaryCardCollapsed") private var summaryCardCollapsed: Bool = false
    @AppStorage("sessionGroupingMode") private var groupingMode: SessionGroupingMode = .byTime
    private static let lastConnectedFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.doesRelativeDateFormatting = true
        formatter.dateStyle = .short
        formatter.timeStyle = .short
        return formatter
    }()

    private func startupLog(_ message: String) {
        print("[APP][STARTUP] \(message)")
    }

    private var activeSessions: [SessionSummary] {
        // Only show as active if the session is actually streaming (agent is responding)
        guard model.serverIsStreaming,
              !model.serverSessionId.isEmpty else { return [] }
        let sessionId = model.serverSessionId
        let sessions = model.serverSessionSummaries.filter { $0.id == sessionId }
        return filterSessions(sessions)
    }

    private var idleSessions: [SessionSummary] {
        // All sessions except the one that's actively streaming
        let activeIds = activeSessions.map { $0.id }
        let sessions = model.serverSessionSummaries.filter { !activeIds.contains($0.id) }
        return filterSessions(sessions)
    }

    private var groupedSessions: [(group: SessionTimeGroup, sessions: [SessionDisplay])] {
        var buckets: [SessionTimeGroup: [SessionDisplay]] = [:]
        let filtered = filterSessions(model.serverSessionSummaries)
        let activeId = model.serverIsStreaming ? model.serverSessionId : nil

        for summary in filtered {
            let group = SessionTimeGroup.group(for: summary.updatedAt)
            let display = SessionDisplay(summary: summary, isActive: summary.id == activeId)
            buckets[group, default: []].append(display)
        }

        return SessionTimeGroup.displayOrder.compactMap { group in
            guard let sessions = buckets[group] else { return nil }
            let sorted = sessions.sorted { lhs, rhs in
                switch (lhs.summary.updatedAt, rhs.summary.updatedAt) {
                case let (lhsDate?, rhsDate?):
                    if lhsDate != rhsDate { return lhsDate > rhsDate }
                    return lhs.summary.id < rhs.summary.id
                case (_?, nil):
                    return true
                case (nil, _?):
                    return false
                case (nil, nil):
                    return lhs.summary.id < rhs.summary.id
                }
            }
            return (group, sorted)
        }
    }

    private static let maxSessionsPerFolder = 5

    private var groupedByFolder: [(group: SessionFolderGroup, sessions: [SessionDisplay], hasMore: Bool)] {
        var buckets: [String: [SessionDisplay]] = [:]
        let filtered = filterSessions(model.serverSessionSummaries)
        let activeId = model.serverIsStreaming ? model.serverSessionId : nil
        let defaultCwd = model.defaultWorkingDirectory

        for summary in filtered {
            let folderGroup = SessionFolderGroup.make(from: summary.cwd, defaultCwd: defaultCwd)
            let display = SessionDisplay(summary: summary, isActive: summary.id == activeId)
            buckets[folderGroup.path, default: []].append(display)
        }

        return buckets.map { path, sessions in
            let group = SessionFolderGroup.make(
                from: path.isEmpty ? nil : path,
                defaultCwd: nil
            )
            let sorted = sessions.sorted { lhs, rhs in
                switch (lhs.summary.updatedAt, rhs.summary.updatedAt) {
                case let (l?, r?):
                    if l != r { return l > r }
                    return lhs.summary.id < rhs.summary.id
                case (_?, nil): return true
                case (nil, _?): return false
                case (nil, nil): return lhs.summary.id < rhs.summary.id
                }
            }
            let hasMore = sorted.count > Self.maxSessionsPerFolder
            let truncated = hasMore ? Array(sorted.prefix(Self.maxSessionsPerFolder)) : sorted
            return (group, truncated, hasMore)
        }
        .sorted { lhs, rhs in
            let lhsDate = lhs.sessions.first?.summary.updatedAt ?? .distantPast
            let rhsDate = rhs.sessions.first?.summary.updatedAt ?? .distantPast
            return lhsDate > rhsDate
        }
    }

    /// iOS (D-113): every connection's sessions for the drawer, newest first, filtered by the search text.
#if os(iOS)
    private var allSessionRows: [AllSessionRow] { model.allSessionRows(query: sessionSearchText) }
#else
    private var allSessionRows: [AllSessionRow] { [] }
#endif

    private var hasProductivityArea: Bool {
        model.selectedServerIsGatewayHome && model.selectedGatewayHasProductivity
    }

    private var area: AppArea { hasProductivityArea ? areaModel.area : .code }

    private var workspaceIds: Set<String> { AreaRules.workspaceIds(gatewayHome.projects) }

    private var productivityWaiting: Int {
        AreaRules.workspaceApprovalCount(model.gatewayApprovals.approvals.map(\.projectId), workspace: workspaceIds)
            + (areaModel.pendingProposals ?? 0)
    }

    private var codeWaiting: Int {
        AreaRules.codeApprovalCount(model.gatewayApprovals.approvals.map(\.projectId), workspace: workspaceIds)
    }

    @ViewBuilder
    private var productivityContent: some View {
        ProductivitySidebar(
            selected: selectedPage,
            waiting: areaModel.pendingProposals == nil && productivityWaiting == 0 ? nil : productivityWaiting,
            failedRoutines: areaModel.failedRoutines,
            recent: AreaRules.recentSessions(gatewayHome.sessions, workspace: workspaceIds)
                .filter { sessionSearchText.isEmpty || ($0.title ?? "").localizedCaseInsensitiveContains(sessionSearchText) },
            runners: model.selectedGatewayInfo?.runners ?? [],
            open: { navigate(to: .productivity($0)) },
            openSession: { navigate(to: .session($0)) }
        )
    }

    /// The row id of the session that is streaming on the selected connection, if any.
    private var activeRowId: String? {
        guard model.serverIsStreaming, let serverId = model.selectedServerId, !model.serverSessionId.isEmpty else { return nil }
        return AllSessionRow.key(serverId: serverId, sessionId: model.serverSessionId)
    }

    /// iOS (D-113): a row on the selected connection opens as before. A row on another connection goes through
    /// the deep-link path, which selects that connection and then opens the session. The drawer then closes.
    private func openFromAllSessions(_ row: AllSessionRow) {
        if row.serverId == model.selectedServerId {
            navigate(to: .session(row.sessionId))
        } else {
            onOpenLink(DeepLink.session(serverId: row.serverId, sessionId: row.sessionId).url)
        }
    }

    private func navigate(to destination: NavigationDestination) {
#if os(macOS)
        splitSelection = destination
#else
        onOpen(destination)
#endif
    }

    #if os(macOS)
    private func sessionWindowKey(for sessionId: String) -> String {
        let serverId = model.selectedServerId?.uuidString ?? "unknown-server"
        return "\(serverId)::\(sessionId)"
    }

    private func openSessionInNewWindow(_ sessionId: String) {
        model.openSession(sessionId)

        if let serverViewModel = model.selectedServerViewModel,
           serverViewModel.selectedSessionId == sessionId,
           let sessionViewModel = serverViewModel.currentSessionViewModel {
            let title = model.serverSessionSummaries.first(where: { $0.id == sessionId })?.title ?? "Session"
            let payload = SessionWindowPayload(
                model: model,
                sessionId: sessionId,
                title: title,
                acpServerViewModel: serverViewModel,
                codexServerViewModel: nil,
                sessionViewModel: sessionViewModel
            )
            let key = SessionWindowStore.shared.store(payload, for: sessionWindowKey(for: sessionId))
            openWindow(id: SessionWindowStore.windowId, value: key)
            return
        }

        if let codexViewModel = model.selectedCodexServerViewModel,
           codexViewModel.selectedSessionId == sessionId,
           let sessionViewModel = codexViewModel.currentSessionViewModel {
            let title = model.serverSessionSummaries.first(where: { $0.id == sessionId })?.title ?? "Session"
            let payload = SessionWindowPayload(
                model: model,
                sessionId: sessionId,
                title: title,
                acpServerViewModel: nil,
                codexServerViewModel: codexViewModel,
                sessionViewModel: sessionViewModel
            )
            let key = SessionWindowStore.shared.store(payload, for: sessionWindowKey(for: sessionId))
            openWindow(id: SessionWindowStore.windowId, value: key)
        }
    }
    #endif

    /// Every platform uses the Button path in this list (D-109): the row calls `navigate`, which sets the
    /// main area on iOS and the detail on macOS.
    @ViewBuilder
    private func destinationTrigger<Label: View>(
        _ destination: NavigationDestination,
        @ViewBuilder label: () -> Label
    ) -> some View {
        Button {
            navigate(to: destination)
        } label: {
            label()
        }
        .buttonStyle(.plain)
    }

    @ViewBuilder
    private func sessionDestinationTrigger(
        _ summary: SessionSummary,
        displayCwd: String?,
        isActive: Bool,
        showCwd: Bool = true
    ) -> some View {
        let destination = NavigationDestination.session(summary.id)
        destinationTrigger(destination) {
            SessionRow(
                title: SessionTitle.display(summary.title, startedAt: summary.updatedAt),
                lastMessage: model.selectedServerId.flatMap {
                    model.getLastMessagePreview(for: $0, sessionId: summary.id)
                },
                cwd: displayCwd,
                isActive: isActive,
                showCwd: showCwd
            )
        }
#if os(macOS)
        .contextMenu {
            if model.canArchiveSessions {
                Button("Archive Session") {
                    model.archiveSession(summary.id)
                }
            }

            Button("Open in New Window") {
                openSessionInNewWindow(summary.id)
            }
        }
#endif
    }

    /// macOS shows the Projects row only when there are projects, as before. iOS always shows it (D-109): a
    /// gateway with no projects still has the Projects view, with its empty state.
    private var showsProjectsRow: Bool {
#if os(macOS)
        !gatewayHome.projects.isEmpty
#else
        true
#endif
    }

    private var newProjectPlacement: ToolbarItemPlacement {
#if os(macOS)
        .automatic
#else
        .navigationBarTrailing
#endif
    }

    private var searchPlacement: SearchFieldPlacement {
#if os(macOS)
        return .toolbar
#else
        return .navigationBarDrawer(displayMode: .automatic)
#endif
    }

    var body: some View {
        // Built once per redraw: the drawer reads these rows in several places below.
        let allRows = allSessionRows
        VStack(spacing: 0) {
            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 16) {
                        if hasProductivityArea && !usesTabBar {
                            AreaSwitch(area: $areaModel.area)
                        } else {
                            SidebarTitleBar(title: "ACP Code")
                        }

                        if area == .productivity {
                            productivityContent
                        } else {
                        // The agent's capabilities and state are a developer view.
                        if model.devModeEnabled {
                            summaryCard
                        }

                        if model.selectedServerIsGatewayHome {
                            ApprovalsBanner(inbox: model.gatewayApprovals, excluding: workspaceIds) { showingApprovals = true }

                            if showsProjectsRow {
                                SidebarNavRow(
                                    title: "Projects",
                                    systemImage: "folder",
                                    count: AreaRules.codeProjects(gatewayHome.projects).count,
                                    identifier: "sidebarProjectsRow"
                                ) {
#if os(macOS)
                                    showingProjects = true
#else
                                    onOpenProjects()
#endif
                                }
                            }
                        }

                        SidebarNewSessionRow(
                            isConnected: model.connectionState == .connected,
                            onNewSession: onNewSession,
                            onCustomDirectory: onCustomDirectory
                        )

                        if model.selectedServerIsGatewayHome && !gatewayHome.projects.isEmpty {
                            SidebarNavRow(
                                title: "On this phone only",
                                systemImage: "iphone",
                                count: nil,
                                identifier: "gatewayPhoneOnlyRow"
                            ) {
                                model.gatewaySessionActions.showingPhoneOnly = true
                            }
                        }

                        // Before the gateway answers, its lists are empty: the sessions kept on the phone show.
                        if model.selectedServerIsGatewayHome && model.selectedGatewayIsLive {
                            if !gatewayHome.projects.isEmpty {
                                SidebarSectionHeader(title: "Sessions")
                            }
                            SidebarGatewaySections(
                                home: gatewayHome,
                                search: sessionSearchText,
                                actions: model.gatewaySessionActions,
                                serverColour: ServerColour.color(index: model.selectedServerId.map { model.serverColourIndex($0) } ?? 0),
                                isConnected: model.connectionState == .connected,
                                runners: model.selectedGatewayInfo?.runners ?? []
                            ) { sessionId in
                                navigate(to: .session(sessionId))
                            }
                            if !allRows.isEmpty {
                                // D-113: the other connections' sessions, below the gateway's own project sections.
                                SidebarSectionHeader(title: "Other connections")
                                AllSessionsSection(rows: allRows, activeRowId: activeRowId, onOpen: openFromAllSessions)
                            }
                        } else if model.serverSessionSummaries.isEmpty && (groupingMode == .byFolder || allRows.isEmpty) {
                            VStack(spacing: 8) {
                                Text("Start a new session to chat with your agent")
                                    .font(.subheadline)
                                    .foregroundStyle(.secondary)

                                Link(destination: URL(string: "https://agmente.halliharp.com/docs/guides/local-agent")!) {
                                    Label("Setup guide", systemImage: "book")
                                        .font(.footnote)
                                }
                            }
                            .multilineTextAlignment(.center)
                            .frame(maxWidth: .infinity, alignment: .center)
                            .padding(.top, 4)
                        } else {
                            SidebarSectionHeader(title: "Sessions")
                            switch groupingMode {
                            case .byTime:
#if os(iOS)
                                // D-113: every connection's sessions, with each row's agent badge (folder mode stays per connection).
                                AllSessionsSection(rows: allRows, activeRowId: activeRowId, onOpen: openFromAllSessions)
#else
                                ForEach(groupedSessions, id: \.group) { group, sessions in
                                    sessionSection(title: group.title, sessions: sessions)
                                }
#endif
                            case .byFolder:
                                ForEach(groupedByFolder, id: \.group) { group, sessions, hasMore in
                                    folderSection(group: group, sessions: sessions, hasMore: hasMore)
                                }
                            }
                        }
                        }
                    }
                    .padding(.vertical, 8)
                    .padding(.horizontal, 16)
                }
                .refreshable {
                    if hasProductivityArea {
                        await areaModel.refresh(service: model.productivityService())
                    }
                    if model.selectedServerIsGatewayHome && model.selectedGatewayIsLive {
                        async let home: Void = gatewayHome.refresh()
                        async let approvals: Void = model.gatewayApprovals.refresh()
                        _ = await (home, approvals)
                    } else {
                        await model.refreshSessions()
                    }
                }
                .sheet(isPresented: $showingProjects, onDismiss: {
                    // The sheet closes first, then the home scrolls to the chosen project's group.
                    guard let projectId = pendingProjectScroll else { return }
                    pendingProjectScroll = nil
                    withAnimation(.easeInOut(duration: 0.25)) {
                        proxy.scrollTo(SidebarScroll.project(projectId), anchor: .top)
                    }
                }) {
                    SidebarProjectsSheet(
                        home: gatewayHome,
                        onPick: { projectId in
                            pendingProjectScroll = projectId
                            showingProjects = false
                        },
                        onClose: { showingProjects = false }
                    )
                }
            }

            SidebarBottomBar(onSettings: onOpenSettings) {
                if hasProductivityArea && !usesTabBar {
                    OtherAreaBar(count: area == .code ? productivityWaiting : codeWaiting,
                                 area: area == .code ? .productivity : .code) {
                        areaModel.area = area == .code ? .productivity : .code
                    }
                }
            }
        }
        .background(ForkColor.page)
        .searchable(
            text: $sessionSearchText,
            isPresented: $searchPresented,
            placement: searchPlacement,
            prompt: "Search sessions"
        )
#if os(iOS)
        .textInputAutocapitalization(.never)
#endif
        .disableAutocorrection(true)
        .sheet(isPresented: Binding(
            get: { model.gatewaySessionActions.showingPhoneOnly },
            set: { model.gatewaySessionActions.showingPhoneOnly = $0 }
        )) {
            // D-106: sessions on this phone that the gateway does not list. Nothing is removed until confirmed.
            GatewayPhoneOnlySheet(actions: model.gatewaySessionActions) {
                model.gatewaySessionActions.showingPhoneOnly = false
            }
        }
        .gatewaySessionDialogs(model.gatewaySessionActions)
        .task(id: "\(model.selectedServerId?.uuidString ?? "")|\(hasProductivityArea)|\(model.selectedGatewayIsLive)|\(areaModel.area.rawValue)") {
            if hasProductivityArea {
                await areaModel.refresh(service: model.productivityService())
            }
        }
        .onChange(of: model.selectedServerId) { _, _ in areaModel.reset() }
        .sheet(isPresented: $showingNewProjectSheet) {
            // D-091: the gateway makes <root>/<name> and registers it; the new project is then selected.
            GatewayNewProjectSheet(
                clientProvider: { [weak model] in model?.selectedGatewayClient() },
                connectionScheme: selectedServerScheme,
                runners: model.selectedGatewayInfo?.runners ?? [],
                defaultRunner: model.selectedGatewayInfo?.defaultRunner,
                onCreated: { project in
                    await gatewayHome.refresh()
                    gatewayHome.select(projectId: project.id)
                },
                onClose: { showingNewProjectSheet = false }
            )
        }
        .sheet(isPresented: $showingApprovals) {
            ApprovalsInboxView(
                inbox: model.gatewayApprovals,
                projects: gatewayHome.projects,
                sessions: gatewayHome.sessions,
                service: model.productivityService(),
                onClose: { showingApprovals = false }
            )
        }
        .toolbar {
            if model.selectedServerIsGatewayHome {
                // D-091: a new project is made inside a configured root on the gateway.
                ToolbarItem(placement: newProjectPlacement) {
                    Button {
                        showingNewProjectSheet = true
                    } label: {
                        Image(systemName: "folder.badge.plus")
                    }
                    .accessibilityLabel("New project")
                    .accessibilityIdentifier("gatewayNewProject")
                }
                // D-097: approve or deny client pairings, and manage the connected clients.
                ToolbarItem(placement: newProjectPlacement) { GatewayConnectionsButton(clientProvider: { [weak model] in model?.selectedGatewayClient() }) }
            }
            if !model.serverSessionSummaries.isEmpty {
                let leadingPlacement: ToolbarItemPlacement = {
#if os(macOS)
                    .automatic
#else
                    .navigationBarLeading
#endif
                }()
                ToolbarItem(placement: leadingPlacement) {
                    Button {
                        withAnimation(.easeInOut(duration: 0.2)) {
                            groupingMode = groupingMode.toggled
                        }
                    } label: {
                        Image(systemName: groupingMode.systemImage)
                    }
                    .accessibilityLabel(groupingMode == .byTime ? "Group by folder" : "Group by time")
                    .accessibilityIdentifier("sessionGroupingToggle")
                }
            }

        }
        .task(id: GatewayHomePollRule.taskKey(base: gatewayRefreshKey, isActive: scenePhase == .active)) {
            // The gateway answers the projects, sessions and approvals from its own database. While the home
            // is on screen and the app is active they refresh every 15 s; a leave, a server change or the app
            // going to the background ends the loop. Coming back to the foreground refreshes at once.
            guard model.selectedServerIsGatewayHome else {
                gatewayHome.configure(serverId: model.selectedServerId, clientProvider: nil)
                model.gatewayApprovals.configure(clientProvider: nil)
                return
            }
            let provider: () -> GatewayClient? = { [weak model] in model?.selectedGatewayClient() }
            gatewayHome.configure(serverId: model.selectedServerId, clientProvider: provider)
            model.gatewayApprovals.configure(clientProvider: provider)
            guard scenePhase == .active else { return }
            while !Task.isCancelled {
                async let home: Void = gatewayHome.refresh()
                async let approvals: Void = model.gatewayApprovals.refresh()
                _ = await (home, approvals)
                try? await Task.sleep(nanoseconds: GatewayHomePollRule.intervalNanoseconds)
            }
        }
        .onAppear {
            startupLog(
                "SessionListPage.onAppear connectionState=\(model.connectionState) isConnecting=\(model.isConnecting) selectedServerId=\(model.selectedServerId?.uuidString ?? "nil") isInitialAppLaunch=\(model.isInitialAppLaunch)"
            )
            // AppViewModel init already schedules the initial cold-launch connection.
            // Skip the view-level auto-connect on first appearance to avoid opening
            // a second socket before the startup task marks the manager as connecting.
            if !model.isInitialAppLaunch,
               model.connectionState == .disconnected,
               !model.isConnecting {
                model.connect()
            }
        }
    }

    /// Changes when the gateway loop must restart: another server, or the same one connected again.
    private var gatewayRefreshKey: String {
        "\(model.selectedServerId?.uuidString ?? "-")|\(model.selectedServerIsGatewayHome)|\(model.selectedGatewayIsLive)|\(model.connectionState)"
    }

    private var summaryCard: some View {
        // A gateway server counts its own sessions by their status; others count the streaming one.
        let active = model.selectedServerIsGatewayHome ? gatewayHome.activeCount : activeSessions.count
        let idle = model.selectedServerIsGatewayHome ? gatewayHome.idleCount : idleSessions.count
        // Use serverAgentInfo (reads from @Published ServerViewModel.agentInfo) instead of
        // currentAgentInfo (reads from non-@Published agentInfoCache) to ensure view updates
        let agentCapabilities = model.serverAgentInfo?.capabilities
        let capabilityVerifications = model.serverAgentInfo?.verifications ?? []
        let lastConnectedLabel = model.lastConnectedAt.map { Self.lastConnectedFormatter.string(from: $0) } ?? "—"
        // Only show ACP capability warnings for true ACP servers.
        // On app restore there can be brief model-switch windows; treat either explicit Codex config
        // or an active Codex view model as Codex to avoid ACP-specific warnings.
        let isCodexServer = model.selectedServer?.serverType == .codexAppServer
            || model.selectedCodexServerViewModel != nil
        let isACPServer = !isCodexServer
        // Only ACP servers have expandable content (capabilities); Codex app-server protocol doesn't provide modes/capabilities
        let hasExpandableContent = isACPServer

        return VStack(alignment: .leading, spacing: 12) {
                // Header row with agent name and collapse toggle
                HStack(alignment: .top) {
                    // No agent name label: the name and version of the agent are not shown here.
                    Spacer()
                    
                    // Collapse/expand toggle - only show if there's expandable content (ACP servers only)
                    if hasExpandableContent {
                        Button {
                            withAnimation(.easeInOut(duration: 0.2)) {
                                summaryCardCollapsed.toggle()
                            }
                        } label: {
                            Image(systemName: summaryCardCollapsed ? "chevron.down" : "chevron.up")
                                .font(.footnote.weight(.semibold))
                                .foregroundStyle(.secondary)
                                .frame(width: 28, height: 28)
                                .background(Color(.systemGray5).opacity(0.6))
                                .clipShape(Circle())
                        }
                        .buttonStyle(.plain)
                    }
                }

                // Collapsible content - ACP servers only (Codex app-server doesn't provide capabilities)
                if !summaryCardCollapsed && hasExpandableContent {
                    if let capabilities = agentCapabilities {
                        AgentCapabilitiesSummary(
                            capabilities: capabilities,
                            verifications: capabilityVerifications
                        )
                    }
                }

                // Active/idle stats (always visible)
                HStack(spacing: 8) {
                    // Always show Codex badge for Codex servers
                    if !isACPServer {
                        HStack(spacing: 4) {
                            Image(systemName: "server.rack")
                                .font(.caption2)
                            Text("Codex")
                                .font(.caption2.weight(.medium))
                        }
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(
                            Capsule()
                                .fill(ForkColor.toneFill(.ok))
                        )
                        .foregroundStyle(.green)
                    }
                    
                    HStack(spacing: 6) {
                        Circle()
                            .fill(healthyGreen)
                            .frame(width: 8, height: 8)
                        Text("\(active) active")
                            .font(.caption.weight(.medium))
                    }

                    HStack(spacing: 6) {
                        Circle()
                            .fill(Color(.systemGray4))
                            .frame(width: 8, height: 8)
                        Text("\(idle) idle")
                            .font(.caption.weight(.medium))
                            .foregroundStyle(.secondary)
                    }
                    
                    // Show logs button when collapsed and dev mode enabled
                    if summaryCardCollapsed && model.devModeEnabled {
                        Spacer()

                        HStack(spacing: 10) {
                            Button {
                                navigate(to: .developerLogs)
                            } label: {
                                HStack(spacing: 4) {
                                    Image(systemName: "doc.text")
                                        .font(.caption2)
                                    Text("Logs")
                                        .font(.caption.weight(.medium))
                                }
                                .foregroundStyle(.secondary)
                            }
                            .buttonStyle(.plain)

                            #if DEBUG && canImport(UIKit)
                            Button {
                                navigate(to: .testTranscript)
                            } label: {
                                HStack(spacing: 4) {
                                    Image(systemName: "rectangle.on.rectangle.angled")
                                        .font(.caption2)
                                    Text("Transcript")
                                        .font(.caption.weight(.medium))
                                }
                                .foregroundStyle(.secondary)
                            }
                            .buttonStyle(.plain)
                            #endif
                        }
                    }
                }

                // Dev mode status (always visible when enabled)
                if model.devModeEnabled {
                    HStack(alignment: .center, spacing: 8) {
                        HStack (spacing: 2) {
                            Image(systemName: model.connectionState == .connected ? "bolt.fill" : "bolt.slash.fill")
                                .font(.caption2)
                            Text(model.stateLabel(model.connectionState))
                                .font(.caption.weight(.medium))
                        }

                        Text(lastConnectedLabel)
                            .font(.caption)
                            .foregroundStyle(.tertiary)
                    }
                    .foregroundStyle(model.connectionState == .connected ? AnyShapeStyle(.secondary) : AnyShapeStyle(ForkColor.tone(.approval)))
                }
            }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, SidebarStyle.rowHorizontalPadding)
        .padding(.vertical, 4)
        .contentShape(Rectangle())
        .onTapGesture {
            guard model.devModeEnabled && !summaryCardCollapsed else { return }
            navigate(to: .developerLogs)
        }
    }

    /// New session, as the old footer and toolbar ran it. A gateway picks a project first (FR-26).
    private func filterSessions(_ sessions: [SessionSummary]) -> [SessionSummary] {
        let query = sessionSearchText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !query.isEmpty else { return sessions }
        let lower = query.lowercased()
        return sessions.filter {
            ($0.title?.lowercased().contains(lower) ?? false) || $0.id.lowercased().contains(lower)
        }
    }

    private func sessionSection(title: String, sessions: [SessionDisplay]) -> some View {
        let defaultCwd = model.defaultWorkingDirectory

        return VStack(alignment: .leading, spacing: 2) {
            SidebarSectionHeader(title: title)

            ForEach(sessions, id: \.id) { session in
                let summary = session.summary
                let displayCwd = summary.cwd ?? defaultCwd
                sessionDestinationTrigger(
                    summary,
                    displayCwd: displayCwd,
                    isActive: session.isActive
                )
            }
        }
    }

    private func folderSection(
        group: SessionFolderGroup,
        sessions: [SessionDisplay],
        hasMore: Bool
    ) -> some View {
        let defaultCwd = model.defaultWorkingDirectory
        let folderWorkingDirectory = group.path.isEmpty ? nil : group.path

        return VStack(alignment: .leading, spacing: 2) {
            FolderHeaderCard(
                displayName: group.displayName,
                path: group.path,
                onAddSession: {
                    model.sendNewSession(workingDirectory: folderWorkingDirectory)
                }
            )

            ForEach(sessions, id: \.id) { session in
                let summary = session.summary
                let displayCwd = summary.cwd ?? defaultCwd
                sessionDestinationTrigger(
                    summary,
                    displayCwd: displayCwd,
                    isActive: session.isActive,
                    showCwd: false
                )
            }

            if hasMore {
                destinationTrigger(.folderSessions(
                    path: group.path,
                    displayName: group.displayName
                )) {
                    HStack {
                        Text("Show More Sessions")
                            .font(.subheadline.weight(.medium))
                        Spacer()
                        Image(systemName: "chevron.right")
                            .font(.footnote.weight(.semibold))
                            .foregroundStyle(.tertiary)
                    }
                    .foregroundStyle(.primary)
                    .padding(.horizontal, SidebarStyle.rowHorizontalPadding)
                    .padding(.vertical, SidebarStyle.rowVerticalPadding)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .accessibilityIdentifier("showMoreFolder_\(group.path)")
            }
        }
    }
}

private struct SessionDisplay: Identifiable {
    let summary: SessionSummary
    let isActive: Bool

    var id: String { summary.id }
}

private enum SessionGroupingMode: String, CaseIterable {
    case byTime
    case byFolder

    var label: String {
        switch self {
        case .byTime: return "Time"
        case .byFolder: return "Folder"
        }
    }

    var systemImage: String {
        switch self {
        case .byTime: return "clock"
        case .byFolder: return "folder"
        }
    }

    var toggled: SessionGroupingMode {
        switch self {
        case .byTime: return .byFolder
        case .byFolder: return .byTime
        }
    }
}

enum SessionTimeGroup: CaseIterable, Hashable {
    case today
    case yesterday
    case thisWeek
    case lastWeek
    case thisMonth
    case lastMonth
    case earlier
    case unknown

    var title: String {
        switch self {
        case .today:
            return "Today"
        case .yesterday:
            return "Yesterday"
        case .thisWeek:
            return "This week"
        case .lastWeek:
            return "Last week"
        case .thisMonth:
            return "This month"
        case .lastMonth:
            return "Last month"
        case .earlier:
            return "Earlier"
        case .unknown:
            return "No date"
        }
    }

    static var displayOrder: [SessionTimeGroup] {
        [.today, .yesterday, .thisWeek, .lastWeek, .thisMonth, .lastMonth, .earlier, .unknown]
    }

    static func group(for date: Date?, calendar: Calendar = .current) -> SessionTimeGroup {
        guard let date else { return .unknown }
        let now = Date()

        if calendar.isDateInToday(date) {
            return .today
        }

        if calendar.isDateInYesterday(date) {
            return .yesterday
        }

        if let currentWeek = calendar.dateInterval(of: .weekOfYear, for: now), currentWeek.contains(date) {
            return .thisWeek
        }

        if let currentWeek = calendar.dateInterval(of: .weekOfYear, for: now),
           let lastWeekStart = calendar.date(byAdding: .weekOfYear, value: -1, to: currentWeek.start),
           let lastWeek = calendar.dateInterval(of: .weekOfYear, for: lastWeekStart),
           lastWeek.contains(date) {
            return .lastWeek
        }

        if let currentMonth = calendar.dateInterval(of: .month, for: now), currentMonth.contains(date) {
            return .thisMonth
        }

        if let currentMonth = calendar.dateInterval(of: .month, for: now),
           let lastMonthStart = calendar.date(byAdding: .month, value: -1, to: currentMonth.start),
           let lastMonth = calendar.dateInterval(of: .month, for: lastMonthStart),
           lastMonth.contains(date) {
            return .lastMonth
        }

        return .earlier
    }
}

private struct SessionFolderGroup: Hashable, Identifiable {
    let path: String
    let displayName: String

    var id: String { path }

    static func make(from cwd: String?, defaultCwd: String?) -> SessionFolderGroup {
        let raw = cwd ?? defaultCwd ?? ""
        let normalized = raw.hasSuffix("/") && raw.count > 1
            ? String(raw.dropLast())
            : raw
        guard !normalized.isEmpty else {
            return SessionFolderGroup(path: "", displayName: "No Folder")
        }
        let last = (normalized as NSString).lastPathComponent
        let display = last.isEmpty ? normalized : last
        return SessionFolderGroup(path: normalized, displayName: display)
    }
}

private struct FolderHeaderCard: View {
    let displayName: String
    let path: String
    var onAddSession: (() -> Void)? = nil
    @Environment(\.colorScheme) private var colorScheme

    private var shouldShowPath: Bool {
        !path.isEmpty && displayName != path
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 8) {
                Image(systemName: "folder")
                    .foregroundStyle(Color.secondary)
                Text(displayName)
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                Spacer(minLength: 8)
                if let onAddSession {
                    Button(action: onAddSession) {
                        Image(systemName: "plus")
                            .font(.footnote.weight(.semibold))
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .accessibilityLabel(path.isEmpty ? "Start new session in default folder" : "Start new session in \(displayName)")
                    .accessibilityIdentifier(path.isEmpty ? "newSessionInFolder_default" : "newSessionInFolder_\(path)")
                }
            }
        }
        .padding(.horizontal, SidebarStyle.rowHorizontalPadding)
        .padding(.top, 6)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

private struct SessionRow: View {
    let title: String
    let lastMessage: String?
    let cwd: String?
    let isActive: Bool
    var showCwd: Bool = true

    private var status: ForkStatusKind { isActive ? .running : .idle }
    private var visibleCwd: String? { showCwd ? cwd : nil }

    var body: some View {
        SidebarSessionRow(
            title: title,
            status: status,
            isHighlighted: isActive,
            accessibilityExtras: [lastMessage ?? "", visibleCwd ?? ""]
        )
    }
}

private struct SessionCardStyle: ViewModifier {
    @Environment(\.colorScheme) private var colorScheme

    func body(content: Content) -> some View {
        content
            .background(
                RoundedRectangle(cornerRadius: 22, style: .continuous)
                    .fill(colorScheme == .dark ? Color(.secondarySystemBackground) : Color.white)
            )
            .shadow(color: Color.black.opacity(colorScheme == .dark ? 0 : 0.05), radius: 10, y: 6)
            .overlay(
                RoundedRectangle(cornerRadius: 22, style: .continuous)
                    .stroke(Color(.systemGray5).opacity(colorScheme == .dark ? 0.4 : 1), lineWidth: colorScheme == .dark ? 0.5 : 1)
            )
    }
}

private struct NewSessionSheet: View {
    @Binding var workingDirectory: String
    let usedWorkingDirectories: [String]
    let onCancel: () -> Void
    let onCreate: () -> Void
    @Environment(\.colorScheme) private var colorScheme

    @ViewBuilder
    private var contentForm: some View {
#if os(macOS)
        ScrollView {
            Form {
                formSections
            }
            .formStyle(.grouped)
            .frame(maxWidth: 680)
            .padding(.horizontal, 24)
            .padding(.vertical, 16)
        }
#else
        Form {
            formSections
        }
#endif
    }

    @ViewBuilder
    private var formSections: some View {
        NewSessionSection(header: NewSessionCopy.placeHeader, content: {
            TextField("Working directory", text: $workingDirectory)
#if os(iOS)
                .textInputAutocapitalization(.never)
#endif
                .disableAutocorrection(true)
                .font(.system(.body, design: .monospaced))
        }, footer: {
            Text(NewSessionCopy.placeFooter)
        })

        let trimmedCurrent = workingDirectory.trimmingCharacters(in: .whitespacesAndNewlines)
        let history = usedWorkingDirectories.filter { $0 != trimmedCurrent }
        if !history.isEmpty {
            Section {
                ForEach(history, id: \.self) { directory in
                    Button {
                        workingDirectory = directory
                    } label: {
                        HStack {
                            Image(systemName: "folder")
                                .foregroundStyle(.secondary)
                            Text(directory)
                                .font(.system(.body, design: .monospaced))
                                .lineLimit(1)
                                .truncationMode(.middle)
                            Spacer()
                        }
                    }
                    .buttonStyle(.plain)
                }
            } header: {
                Text("Previously Used")
            } footer: {
                Text("Tap to fill the working directory.")
            }
        }
    }

    var body: some View {
        NavigationStack {
            contentForm
            .navigationTitle("New Session")
#if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
#endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel", action: onCancel)
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Create", action: onCreate)
                        .fontWeight(.semibold)
                }
            }
        }
#if os(macOS)
        .frame(minWidth: 700, idealWidth: 760, minHeight: 430, idealHeight: 520)
#else
        .presentationDetents([.medium])
#endif
    }
}

private struct DeveloperLogsView: View {
    @ObservedObject var log: ServerLogStore
    var body: some View {
        ScrollViewReader { proxy in
            ScrollView {
                if log.lines.isEmpty {
                    ContentUnavailableView(
                        "No Logs",
                        systemImage: "doc.plaintext",
                        description: Text("Requests and responses will appear here while you interact with the agent.")
                    )
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    LazyVStack(alignment: .leading, spacing: 12) {
                        ForEach(log.lines) { update in
                            DeveloperLogRow(log: update)
                                .id(update.id)
                        }
                    }
                    .padding(.horizontal)
                    .padding(.vertical, 12)
                }
            }
            .background(Color(.systemGroupedBackground))
            .onChange(of: log.lines) { _, newValue in
                guard let last = newValue.last else { return }
                withAnimation { proxy.scrollTo(last.id, anchor: .bottom) }
            }
            .onAppear {
                if let last = log.lines.last {
                    proxy.scrollTo(last.id, anchor: .bottom)
                }
            }
        }
        .navigationTitle("Server Logs")
#if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
#endif
        .background(Color(.systemGroupedBackground))
    }
}

private struct DeveloperLogRow: View {
    let log: LogLine
    @State private var isExpanded = false
    @Environment(\.colorScheme) private var colorScheme

    private var expandedDetails: String? {
        log.prettyDetails ?? log.details
    }

    var body: some View {
        DisclosureGroup(isExpanded: $isExpanded) {
            if let details = expandedDetails {
                ScrollView([.vertical, .horizontal], showsIndicators: true) {
                    Text(details)
                        .font(.footnote.monospaced())
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.top, 8)
            } else {
                Text(log.message)
                    .font(.footnote.monospaced())
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.top, 4)
            }
        } label: {
            HStack(alignment: .firstTextBaseline, spacing: 12) {
                VStack(alignment: .leading, spacing: 4) {
                    Text(log.title.isEmpty ? "Log Entry" : log.title)
                        .font(.subheadline.weight(.semibold))
                        .lineLimit(2)
                        .frame(maxWidth: .infinity, alignment: .leading)

                    if let details = log.details {
                        Text(details)
                            .font(.caption.monospaced())
                            .foregroundStyle(.secondary)
                            .lineLimit(1)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }

                Spacer(minLength: 8)

                Text(log.timestampLabel)
                    .font(.caption.monospaced())
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(14)
        .background(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .fill(colorScheme == .dark ? Color(.secondarySystemBackground) : Color.white)
        )
        .overlay(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .stroke(Color(.systemGray5).opacity(colorScheme == .dark ? 0.4 : 1), lineWidth: colorScheme == .dark ? 0.5 : 1)
        )
        .shadow(color: Color.black.opacity(colorScheme == .dark ? 0 : 0.04), radius: 8, y: 4)
    }
}

private struct FolderSessionsView: View {
    @ObservedObject var model: AppViewModel
    let folderPath: String
    let folderDisplayName: String
    @Binding var splitSelection: NavigationDestination?
    @State private var searchText: String = ""
    @Environment(\.openWindow) private var openWindow

    private var sessionsInFolder: [SessionDisplay] {
        let activeId = model.serverIsStreaming ? model.serverSessionId : nil
        let defaultCwd = model.defaultWorkingDirectory
        return model.serverSessionSummaries
            .filter { session in
                let sessionCwd: String
                if let cwd = session.cwd {
                    sessionCwd = cwd.hasSuffix("/") && cwd.count > 1
                        ? String(cwd.dropLast()) : cwd
                } else {
                    sessionCwd = defaultCwd
                }
                return folderPath.isEmpty
                    ? sessionCwd.isEmpty
                    : sessionCwd == folderPath
            }
            .filter { session in
                let query = searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
                guard !query.isEmpty else { return true }
                return (session.title?.lowercased().contains(query) ?? false)
                    || session.id.lowercased().contains(query)
            }
            .sorted { lhs, rhs in
                switch (lhs.updatedAt, rhs.updatedAt) {
                case let (l?, r?):
                    if l != r { return l > r }
                    return lhs.id < rhs.id
                case (_?, nil): return true
                case (nil, _?): return false
                case (nil, nil): return lhs.id < rhs.id
                }
            }
            .map { SessionDisplay(summary: $0, isActive: $0.id == activeId) }
    }

    private var groupedSessionsInFolder: [(group: SessionTimeGroup, sessions: [SessionDisplay])] {
        var buckets: [SessionTimeGroup: [SessionDisplay]] = [:]

        for session in sessionsInFolder {
            let group = SessionTimeGroup.group(for: session.summary.updatedAt)
            buckets[group, default: []].append(session)
        }

        return SessionTimeGroup.displayOrder.compactMap { group in
            guard let sessions = buckets[group] else { return nil }
            let sorted = sessions.sorted { lhs, rhs in
                switch (lhs.summary.updatedAt, rhs.summary.updatedAt) {
                case let (l?, r?):
                    if l != r { return l > r }
                    return lhs.summary.id < rhs.summary.id
                case (_?, nil): return true
                case (nil, _?): return false
                case (nil, nil): return lhs.summary.id < rhs.summary.id
                }
            }
            return (group, sorted)
        }
    }

    private func navigate(to destination: NavigationDestination) {
#if os(macOS)
        splitSelection = destination
#endif
    }

    #if os(macOS)
    private func sessionWindowKey(for sessionId: String) -> String {
        let serverId = model.selectedServerId?.uuidString ?? "unknown-server"
        return "\(serverId)::\(sessionId)"
    }

    private func openSessionInNewWindow(_ sessionId: String) {
        model.openSession(sessionId)

        if let serverViewModel = model.selectedServerViewModel,
           serverViewModel.selectedSessionId == sessionId,
           let sessionViewModel = serverViewModel.currentSessionViewModel {
            let title = model.serverSessionSummaries.first(where: { $0.id == sessionId })?.title ?? "Session"
            let payload = SessionWindowPayload(
                model: model,
                sessionId: sessionId,
                title: title,
                acpServerViewModel: serverViewModel,
                codexServerViewModel: nil,
                sessionViewModel: sessionViewModel
            )
            let key = SessionWindowStore.shared.store(payload, for: sessionWindowKey(for: sessionId))
            openWindow(id: SessionWindowStore.windowId, value: key)
            return
        }

        if let codexViewModel = model.selectedCodexServerViewModel,
           codexViewModel.selectedSessionId == sessionId,
           let sessionViewModel = codexViewModel.currentSessionViewModel {
            let title = model.serverSessionSummaries.first(where: { $0.id == sessionId })?.title ?? "Session"
            let payload = SessionWindowPayload(
                model: model,
                sessionId: sessionId,
                title: title,
                acpServerViewModel: nil,
                codexServerViewModel: codexViewModel,
                sessionViewModel: sessionViewModel
            )
            let key = SessionWindowStore.shared.store(payload, for: sessionWindowKey(for: sessionId))
            openWindow(id: SessionWindowStore.windowId, value: key)
        }
    }
    #endif

    @ViewBuilder
    private func destinationTrigger<Label: View>(
        _ destination: NavigationDestination,
        @ViewBuilder label: () -> Label
    ) -> some View {
#if os(macOS)
        Button {
            navigate(to: destination)
        } label: {
            label()
        }
        .buttonStyle(.plain)
#else
        NavigationLink(value: destination) {
            label()
        }
        .buttonStyle(.plain)
#endif
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                FolderHeaderCard(displayName: folderDisplayName, path: folderPath)
                .padding(.horizontal, 16)

                folderSessionsContent
            }
            .padding(.vertical, 8)
        }
        .navigationTitle(folderDisplayName)
#if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
#endif
        .searchable(text: $searchText, prompt: "Search sessions")
#if os(iOS)
        .textInputAutocapitalization(.never)
#endif
        .disableAutocorrection(true)
    }

    @ViewBuilder
    private var folderSessionsContent: some View {
        let grouped = groupedSessionsInFolder
        if grouped.isEmpty {
            ContentUnavailableView(
                "No Sessions",
                systemImage: "tray",
                description: Text("No sessions found in this folder.")
            )
            .padding(.horizontal, 16)
        } else {
            VStack(alignment: .leading, spacing: 20) {
                ForEach(grouped, id: \.group) { entry in
                    folderTimeSection(group: entry.group, sessions: entry.sessions)
                }
            }
            .padding(.horizontal, 16)
        }
    }

    private func folderTimeSection(group: SessionTimeGroup, sessions: [SessionDisplay]) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            Text(group.title)
                .font(.footnote.weight(.semibold))
                .foregroundStyle(.secondary)
                .textCase(.uppercase)

            VStack(spacing: 12) {
                ForEach(sessions, id: \.id) { session in
                    folderSessionRow(session)
                }
            }
        }
    }

    private func folderSessionRow(_ session: SessionDisplay) -> some View {
        let summary = session.summary
        return destinationTrigger(.session(summary.id)) {
            SessionRow(
                title: SessionTitle.display(summary.title, startedAt: summary.updatedAt),
                lastMessage: model.selectedServerId.flatMap {
                    model.getLastMessagePreview(for: $0, sessionId: summary.id)
                },
                cwd: summary.cwd,
                isActive: session.isActive,
                showCwd: false
            )
        }
#if os(macOS)
        .contextMenu {
            if model.canArchiveSessions {
                Button("Archive Session") {
                    model.archiveSession(summary.id)
                }
            }

            Button("Open in New Window") {
                openSessionInNewWindow(summary.id)
            }
        }
#endif
    }
}

private enum NavigationDestination: Hashable {
    case session(String)
    case developerLogs
#if DEBUG && canImport(UIKit)
    case testTranscript
#endif
    case folderSessions(path: String, displayName: String)
    /// A gateway project's screen, in the iOS main area (D-109). Never pushed on macOS.
    case projectDetail(String)
    /// A screen of the productivity area (D-152).
    case productivity(ProductivityPage)
}

#if !os(macOS)
/// The round menu button that opens the session drawer (D-109). Its label and identifier are what UI tests use.
struct DrawerMenuItem: ToolbarContent {
    var isHidden = false
    let openDrawer: () -> Void

    var body: some ToolbarContent {
        if !isHidden {
            ToolbarItem(placement: .navigationBarLeading) {
                Button(action: openDrawer) {
                    Image(systemName: "line.3.horizontal")
                }
                .accessibilityLabel("Sessions")
                .accessibilityIdentifier("drawerMenuButton")
            }
        }
    }
}
#endif

/// iOS (D-109): a session that is the only entry of the path hides the back button and shows the menu button.
/// Deeper entries keep the system back button. macOS gets the view unchanged.
private struct DrawerEntryModifier: ViewModifier {
    let isOnlyEntry: Bool
    var hidesMenu = false
    let openDrawer: () -> Void

    func body(content: Content) -> some View {
#if os(macOS)
        content
#else
        content
            .navigationBarBackButtonHidden(isOnlyEntry)
            .toolbar {
                if isOnlyEntry {
                    DrawerMenuItem(isHidden: hidesMenu, openDrawer: openDrawer)
                }
            }
#endif
    }
}

extension View {
    func sessionCardStyle() -> some View {
        self.modifier(SessionCardStyle())
    }
}

/// A simple flow layout that wraps items horizontally.
struct FlowLayout: Layout {
    var spacing: CGFloat = 8
    
    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let result = arrangeSubviews(proposal: proposal, subviews: subviews)
        return result.size
    }
    
    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let result = arrangeSubviews(proposal: proposal, subviews: subviews)
        for (index, frame) in result.frames.enumerated() {
            subviews[index].place(at: CGPoint(x: bounds.minX + frame.minX, y: bounds.minY + frame.minY), proposal: .init(frame.size))
        }
    }
    
    private func arrangeSubviews(proposal: ProposedViewSize, subviews: Subviews) -> (size: CGSize, frames: [CGRect]) {
        let maxWidth = proposal.width ?? .infinity
        var frames: [CGRect] = []
        var currentX: CGFloat = 0
        var currentY: CGFloat = 0
        var lineHeight: CGFloat = 0
        var totalWidth: CGFloat = 0
        
        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            
            if currentX + size.width > maxWidth && currentX > 0 {
                currentX = 0
                currentY += lineHeight + spacing
                lineHeight = 0
            }
            
            frames.append(CGRect(x: currentX, y: currentY, width: size.width, height: size.height))
            lineHeight = max(lineHeight, size.height)
            currentX += size.width + spacing
            totalWidth = max(totalWidth, currentX - spacing)
        }
        
        return (CGSize(width: totalWidth, height: currentY + lineHeight), frames)
    }
}

#Preview {
    ContentView()
}
