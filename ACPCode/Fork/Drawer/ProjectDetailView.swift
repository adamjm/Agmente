import SwiftUI
import ACPClient

// A project's screen in the main area (D-109): its name as the title, its sessions newest first, and a
// "New session" button that uses the same sheet as the gateway's new-session flow, with this project chosen.

struct ProjectDetailView: View {
    @ObservedObject var home: GatewayHomeModel
    let projectId: String
    let isConnected: Bool
    let mcpClient: () -> GatewayClient?
    /// Opens a session in the main area (the caller pushes it).
    let onOpenSession: (String) -> Void
    /// Starts a session in the chosen project. The caller sends it, as the gateway's new-session flow does.
    /// Returns the gateway's message when the session could not be started, else nil.
    let onCreateSession: (GatewayProject, [String]?, GatewayNewSessionChoice) async -> String?
    /// What each runner last offered on this device, for the sheet's Model and Mode menus (FR-89).
    var controlOffer: (String) -> RunnerControlMemory.Offer? = { _ in nil }
    /// The runners the gateway lists (multi-runner). Empty when there is no choice to show.
    var runners: [GatewayRunner] = []
    /// The gateway's default runner id, for the new-session sheet.
    var defaultRunner: String?
    /// Asks to delete a session (the caller confirms first). Nil hides the action.
    var onDeleteSession: ((GatewaySession) -> Void)?
    /// The git chip and its sheet. Nil hides them.
    var git: GitStore?
    /// True when the gateway lists `files2` (FR-86). Hides the Files row otherwise.
    var supportsFiles: Bool = false

    @State private var showingNewSession = false
    /// The Upload File sheet for this project (D-115).
    @State private var showingUpload = false
    @State private var showingFiles = false

    private var project: GatewayProject? {
        home.projects.first { $0.id == projectId }
    }

    var body: some View {
        Group {
            if let project {
                details(for: project)
            } else {
                Text("This project is no longer listed.")
                    .font(.subheadline)
                    .foregroundStyle(ForkColor.textSecondary)
                    .padding()
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .accessibilityIdentifier("projectDetailMissing")
            }
        }
        .navigationTitle(project?.name ?? "Project")
#if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
#endif
        .sheet(isPresented: $showingNewSession) {
            GatewayNewSessionSheet(
                projects: AreaRules.codeProjects(home.projects),
                initialSelection: projectId,
                mcpClient: mcpClient,
                runners: runners,
                defaultRunner: defaultRunner,
                controlOffer: controlOffer,
                onCancel: { showingNewSession = false },
                onCreate: { chosen, mcpIDs, choice in
                    let message = await onCreateSession(chosen, mcpIDs, choice)
                    if message == nil { showingNewSession = false }
                    return message
                }
            )
        }
        .modifier(OptionalGitSheet(store: git))
        .sheet(isPresented: $showingFiles) {
            if let source = home.uploadClient() {
                FileBrowserSheet(projectId: projectId, title: project?.name ?? "Files", source: source)
            }
        }
        .sheet(isPresented: $showingUpload) {
            GatewayFileUploadSheet(
                projectId: projectId,
                projectName: project?.name ?? "project",
                clientProvider: { home.uploadClient() },
                onClose: { showingUpload = false }
            )
        }
    }

    private func details(for project: GatewayProject) -> some View {
        let sessions = ProjectsLogic.sessions(in: project.id, from: home.sessions)
        return List {
            Section {
                VStack(alignment: .leading, spacing: 6) {
                    Text(project.path)
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                        .lineLimit(2)
                        .truncationMode(.middle)
                    if GatewayRunnerRules.projectRunnerName(project, runners: runners) != nil,
                       let runner = runners.first(where: { $0.id == project.runner }) {
                        RunnerIsolationLabel(runner: runner)
                            .font(.caption)
                            .foregroundStyle(ForkColor.textSecondary)
                            .accessibilityIdentifier("projectDetailRunner")
                        ProjectIsolationNote(runners: runners)
                    }
                    if project.ownMcp {
                        // The owner should know these servers come from the project folder, not from the gateway's Tools.
                        Text(ProjectDetailCopy.ownMcp)
                            .font(.footnote)
                            .foregroundStyle(ForkColor.textSecondary)
                            .accessibilityIdentifier("projectDetailOwnMcp")
                    }
                    SidebarProjectHeader(
                        section: GatewayProjectSection(project: project, sessions: sessions),
                        home: home,
                        git: git,
                        showsName: false
                    )
                    .padding(.horizontal, -SidebarStyle.rowHorizontalPadding)
                }
                .forkCardRow(.first)
                Button {
                    showingNewSession = true
                } label: {
                    Label("New session", systemImage: "square.and.pencil")
                        .font(.body.weight(.semibold))
                        .forkHitTarget()
                }
                .forkCardRow(.middle)
                .disabled(!isConnected)
                .accessibilityIdentifier("projectNewSessionButton")
                if let reason = NewSessionHint.disabledReason(isConnected: isConnected) {
                    Text(reason)
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityIdentifier("projectNewSessionDisabledReason")
                }
                if isConnected, BobSkillsRule.offersSkills(projectRunner: project.runner, runners: runners),
                   let client = mcpClient() {
                    NavigationLink {
                        ProjectSkillsScreen(client: client, projectId: projectId)
                    } label: {
                        Label("Skills", systemImage: "sparkles")
                            .font(.body.weight(.semibold))
                            .forkHitTarget()
                    }
                    .forkCardRow(.middle)
                    .accessibilityIdentifier("projectSkillsLink")
                }
                Button {
                    showingUpload = true
                } label: {
                    Label("Upload File", systemImage: "square.and.arrow.up")
                        .font(.body.weight(.semibold))
                        .forkHitTarget()
                }
                .forkCardRow(supportsFiles ? .middle : .last)
                .disabled(!isConnected)
                .accessibilityIdentifier("projectUploadButton")
                if supportsFiles {
                    Button {
                        showingFiles = true
                    } label: {
                        Label("Files", systemImage: "folder")
                            .font(.body.weight(.semibold))
                            .forkHitTarget()
                    }
                    .forkCardRow(.last)
                    .disabled(!isConnected)
                    .accessibilityIdentifier("projectFilesButton")
                }
            }

            Section {
                if sessions.isEmpty {
                    Text("No sessions yet")
                        .font(.subheadline)
                        .foregroundStyle(ForkColor.textSecondary)
                        .forkCardRow()
                }
                ForEach(Array(sessions.enumerated()), id: \.element.id) { index, session in
                    Button {
                        onOpenSession(session.sessionId)
                    } label: {
                        SidebarSessionRow(
                            title: session.title ?? SessionTitle.untitled,
                            status: ForkStatusKind(session.status),
                            unread: session.unread,
                            isHighlighted: session.status == .running,
                            secondary: GatewaySessionRunnerRules.sessionLabel(session, project: project, runners: runners),
                            actsWithoutAsking: session.autoApprove
                        )
                    }
                    .buttonStyle(.plain)
                    // The row brings its own padding; these insets (which win over the card's) line its
                    // title up with the other rows and keep the running highlight inside the card.
                    .listRowInsets(EdgeInsets(top: 2, leading: ForkSpacing.s16 * 2 - SidebarStyle.rowHorizontalPadding,
                                              bottom: 2, trailing: ForkSpacing.s16 * 2 - SidebarStyle.rowHorizontalPadding))
                    .forkCardRow(ForkCardPosition(index: index, count: sessions.count))
                    .accessibilityIdentifier("gatewaySession.\(session.sessionId)")
                    .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                        if let onDeleteSession, !GatewayStopRules.canStopTurn(session.status) {
                            Button(role: .destructive) { onDeleteSession(session) } label: {
                                Label(GatewayDeleteCopy.button, systemImage: "trash")
                            }
                            .accessibilityIdentifier("gatewaySessionDeleteSwipe.\(session.sessionId)")
                        }
                    }
                }
            } header: {
                ForkSectionHeader(title: "Sessions")
                    .forkPageRow()
            }
        }
#if os(iOS)
        .forkCardList()
#endif
        .refreshable { await home.refresh() }
    }
}

private struct OptionalGitSheet: ViewModifier {
    let store: GitStore?

    func body(content: Content) -> some View {
        if let store {
            content.gitHomeTabSheet(store: store)
        } else {
            content
        }
    }
}

/// The words of the project screen that are not from the gateway.
enum ProjectDetailCopy {
    /// Shown when the project has its own MCP servers in its folder (`ownMcp`). The gateway's Tools do not reach them.
    static let ownMcp = "This project has its own MCP servers. Bob starts them itself."
}
