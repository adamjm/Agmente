import SwiftUI
import ACPClient

private let healthyGreen = Color(.sRGB, red: 73/255, green: 210/255, blue: 123/255, opacity: 1)

struct ContentView: View {
    @Environment(\.colorScheme) private var colorScheme
    /// The process-wide model (see ForkProcessModel). It is created at launch, so the view never makes a second one.
    @StateObject private var model: AppViewModel
    @State private var addServerSheet: AddServerSheet?
    @State private var showingSettings = false
    @State private var showingMCPServers = false // gateway MCP list (FR-40), opened from the More menu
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
    @Environment(\.scenePhase) private var scenePhase

    init() {
        _model = StateObject(wrappedValue: ForkProcessModel.shared)
    }

    /// Opens the session a link or a tapped notification names. A link only navigates (D-041): it never
    /// sends a prompt, answers an approval or changes a setting.
    private func handleDeepLink(_ url: URL) {
        pendingProductivityLink = nil // the newest link wins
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
        areaModel.area = .productivity
#if os(macOS)
        splitSelection = .productivity(page)
#else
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
                .onChange(of: areaModel.area) { _, area in
                    // Beside a fixed column, switching area also changes what the main area shows.
                    guard sidebarPinned else { return }
                    var page: ProductivityPage?
                    if case .productivity(let shown) = navigationPath.first { page = shown }
                    if AreaRules.clearsMainArea(switchingTo: area, showing: page) { navigationPath = [] }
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
        .sheet(isPresented: $showingMCPServers) {
            if let serverId = model.selectedServerId {
                GatewayMCPServersSheet(serverId: serverId)
            }
        }
        .onChange(of: scenePhase) { _, newPhase in
            startupLog("scenePhase changed to \(String(describing: newPhase))")
            ApprovalLiveActivityCoordinator.shared.setForeground(newPhase == .active)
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

            let preserved = navigationPath.filter { destination in
                switch destination {
                case .developerLogs, .folderSessions: return true
                default: return false
                }
            }

            if newValue.isEmpty {
                navigationPath = preserved
            } else {
                if navigationPath.last != .session(newValue) {
                    navigationPath = preserved + [.session(newValue)]
                }
                drawerOpen = false // D-109: a session shown by the app closes the drawer
            }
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
                let preserved = navigationPath.filter { destination in
                    switch destination {
                    case .developerLogs, .folderSessions: return true
                    default: return false
                    }
                }
                navigationPath = preserved + [.session(sessionId)]
                drawerOpen = false
            }
            // After the restore above, so a tap that launched the app is not overwritten by it.
            openTappedNotification()
#endif
        }
        .onChange(of: model.selectedProductivityReadiness) { _, readiness in
            finishPendingProductivityLink(readiness)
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
            Button("OK", role: .cancel) { model.selectedServerViewModel?.dismissSessionCreateError() }
        } message: {
            Text(model.selectedServerViewModel?.sessionCreateError ?? "")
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
            SessionListPage(
                model: model,
                areaModel: areaModel,
                splitSelection: $splitSelection,
                selectedPage: selectedProductivityPage,
                onOpen: openFromDrawer,
                onOpenProjects: openProjectsFromDrawer,
                onOpenLink: { handleDeepLink($0) },
                onOpenSettings: { showingSettings = true }
            )
            .readableColumn()
        }
    }

#if !os(macOS)
    /// iOS main area (D-109): the open session, or the root. `navigationPath` decides what shows.
    var mainStack: some View {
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
    }

    /// The root of the iOS main area: the Projects view for a gateway server, else a "No session open" view.
    @ViewBuilder
    var mainRoot: some View {
        if sidebarPinned && showsProductivityRoot {
            // The column is always there, so the productivity area needs a screen of its own at the root.
            productivityView(.approvals)
        } else if model.selectedServerIsGatewayHome {
            ProjectsView(
                home: model.gatewayHome,
                isConnected: model.connectionState == .connected,
                clientProvider: { [weak model] in model?.selectedGatewayClient() },
                connectionScheme: model.servers.first(where: { $0.id == model.selectedServerId })?.scheme ?? "wss",
                runners: model.selectedGatewayInfo?.runners ?? [],
                defaultRunner: model.selectedGatewayInfo?.defaultRunner,
                onOpenProject: { projectId in navigationPath.append(.projectDetail(projectId)) }
            )
        } else {
            NoSessionOpenView(onOpenDrawer: sidebarPinned ? nil : { drawerOpen = true })
                .navigationTitle("")
                .navigationBarTitleDisplayMode(.inline)
        }
    }

#endif

    /// A row or button in the drawer shows its destination in the main area and closes the drawer (D-109).
    func openFromDrawer(_ destination: NavigationDestination) {
        pendingProductivityLink = nil
        navigationPath = [destination]
        drawerOpen = false
    }

    /// The drawer's Projects row (D-109): the Projects view is the root of the main area.
    func openProjectsFromDrawer() {
        pendingProductivityLink = nil
        navigationPath = []
        drawerOpen = false
    }

    /// Starts a session in a project from the project screen, as the gateway's new-session sheet does (FR-26).
    func startSession(in project: GatewayProject, mcpIDs: [String]?, choice: GatewayNewSessionChoice) async -> String? {
        await model.startGatewaySession(in: project, mcpIDs: mcpIDs, choice: choice)
    }

    private var showsProductivityRoot: Bool {
        areaModel.area == .productivity && model.productivityService() != nil
    }

    /// The productivity screen in the main area, so the drawer can mark its row.
    var selectedProductivityPage: ProductivityPage? {
#if os(macOS)
        let current = splitSelection
#else
        let current = navigationPath.first
#endif
        if case .productivity(let page) = current { return page }
        if current == nil && sidebarPinned && showsProductivityRoot { return .approvals }
        return nil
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
                ProposalInboxView(service: service, inbox: model.gatewayApprovals,
                                  projects: model.gatewayHome.projects, sessions: model.gatewayHome.sessions)
            case .routines:
                RoutinesView(service: service, openSession: { openFromDrawer(.session($0)) })
            case .tools:
                ToolsView(service: service, onStart: openStartedSession)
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
            TodayView(service: service, cache: cache, serverId: service.draftScope, queueURL: queue)
        case .upcoming:
            UpcomingView(service: service, cache: cache, serverId: service.draftScope).navigationTitle("Upcoming")
        default:
            TasksView(service: service, cache: cache, serverId: service.draftScope, queueURL: queue)
        }
    }

    private func openStartedSession(_ sessionId: String) {
        Task {
            await model.gatewayHome.refresh()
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
                runners: model.selectedGatewayInfo?.runners ?? [],
                defaultRunner: model.selectedGatewayInfo?.defaultRunner,
                onDeleteSession: { session in
                    model.gatewaySessionActions.requestDelete(sessionId: session.sessionId, title: session.title)
                },
                git: model.gitStore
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
                        Label("MCP Servers", systemImage: "puzzlepiece.extension")
                    }
                    .accessibilityIdentifier("gatewayMCPServers")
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
    /// Reveals the search field from the header's search button.
    @State private var searchPresented: Bool = false
    @State private var showingProjects: Bool = false
    @State private var pendingProjectScroll: String?
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.openWindow) private var openWindow
    @State private var sessionSearchText: String = ""
    @State private var showingNewSessionSheet: Bool = false
    @State private var customWorkingDirectory: String = ""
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
                title: summary.title ?? "New Chat",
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
                        if hasProductivityArea {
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
                            onNewSession: startNewSession,
                            onCustomDirectory: openCustomDirectorySheet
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

                        if model.selectedServerIsGatewayHome {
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
                    if model.selectedServerIsGatewayHome {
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
                if hasProductivityArea {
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
        .task(id: "\(model.selectedServerId?.uuidString ?? "")|\(hasProductivityArea)|\(areaModel.area.rawValue)") {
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
                excluding: hasProductivityArea ? workspaceIds : [],
                onClose: { showingApprovals = false }
            )
        }
        .sheet(isPresented: $showingNewSessionSheet) {
            if model.selectedServerIsGatewayHome {
                // A gateway server picks a project, not a path (FR-26).
                GatewayNewSessionSheet(
                    projects: AreaRules.codeProjects(gatewayHome.projects),
                    initialSelection: gatewayHome.selectedProjectId,
                    blankWorkingDirectory: model.defaultWorkingDirectory.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
                    mcpClient: { [weak model] in model?.selectedGatewayClient() },
                    runners: model.selectedGatewayInfo?.runners ?? [],
                    defaultRunner: model.selectedGatewayInfo?.defaultRunner,
                    onCancel: { showingNewSessionSheet = false },
                    onCreate: { project, mcpIDs, choice in
                        let message = await model.startGatewaySession(in: project, mcpIDs: mcpIDs, choice: choice)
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
        .task(id: gatewayRefreshKey) {
            // The gateway answers the projects, sessions and approvals from its own database. While the home
            // is on screen they refresh every 15 s; a leave or a server change ends the loop.
            guard model.selectedServerIsGatewayHome else {
                gatewayHome.configure(serverId: model.selectedServerId, clientProvider: nil)
                model.gatewayApprovals.configure(clientProvider: nil)
                return
            }
            let provider: () -> GatewayClient? = { [weak model] in model?.selectedGatewayClient() }
            gatewayHome.configure(serverId: model.selectedServerId, clientProvider: provider)
            model.gatewayApprovals.configure(clientProvider: provider)
            while !Task.isCancelled {
                async let home: Void = gatewayHome.refresh()
                async let approvals: Void = model.gatewayApprovals.refresh()
                _ = await (home, approvals)
                try? await Task.sleep(nanoseconds: 15_000_000_000)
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
        "\(model.selectedServerId?.uuidString ?? "-")|\(model.selectedServerIsGatewayHome)|\(model.connectionState)"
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
                                .fill(Color.green.opacity(0.15))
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
                    .foregroundStyle(model.connectionState == .connected ? AnyShapeStyle(.secondary) : AnyShapeStyle(Color.orange))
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
    private func startNewSession() {
        guard model.connectionState == .connected else { return }
        if model.selectedServerIsGatewayHome {
            showingNewSessionSheet = true
        } else {
            model.sendNewSession()
        }
    }

    /// The custom working directory option of the New session menu.
    private func openCustomDirectorySheet() {
        guard model.connectionState == .connected else { return }
        customWorkingDirectory = model.workingDirectory
        showingNewSessionSheet = true
    }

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
            return "Unknown"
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
        Section {
            TextField("Working directory", text: $workingDirectory)
#if os(iOS)
                .textInputAutocapitalization(.never)
#endif
                .disableAutocorrection(true)
                .font(.system(.body, design: .monospaced))
        } header: {
            Text("Working Directory")
        } footer: {
            Text("The directory where the agent will operate for this session.")
        }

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
                title: summary.title ?? "New Chat",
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
