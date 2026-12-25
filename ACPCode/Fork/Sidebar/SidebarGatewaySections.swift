import SwiftUI
import ACPClient

// The gateway home in the sidebar style (FR-26). It uses the same model, ordering, search and actions as
// `GatewayHomeSections`: sessions grouped by project, newest first, with the agent state and git chip on
// each project header. Only the rows and headers are drawn differently.

/// A project's line on its own screen: the unread count, the agent state, auto-approve and the git chip.
/// Its context menu switches auto-approve.
struct SidebarProjectHeader: View {
    let section: GatewayProjectSection
    @ObservedObject var home: GatewayHomeModel
    var git: GitStore?
    /// Off where the screen already carries the project's name.
    var showsName = true
    @State private var confirmingAutoApprove = false

    private var autoApprove: Bool { section.project?.autoApprove ?? false }

    var body: some View {
        HStack(spacing: 8) {
            if showsName {
                Image(systemName: "folder")
                    .font(.subheadline)
                    .accessibilityHidden(true)
                Text(section.title)
                    .font(.subheadline.weight(.semibold))
                    .lineLimit(1)
            }
            if let branch = section.project?.branch {
                Text(branch)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .accessibilityIdentifier("gatewayProjectBranch.\(section.id)")
            }
            if section.unread > 0 {
                Text("\(section.unread)")
                    .font(.caption2.weight(.bold))
                    .padding(.horizontal, 7).padding(.vertical, 2)
                    .background(Capsule().fill(ForkColor.buttonPrimary))
                    .foregroundStyle(.white)
                    .accessibilityLabel("\(section.unread) unread")
            }
            if let agent = home.agentState(for: section.id) {
                GatewayAgentStateLabel(projectId: section.id, agent: agent)
            }
            if autoApprove {
                Label("Auto-approve", systemImage: "checkmark.shield")
                    .labelStyle(.titleAndIcon)
                    .font(.caption2.weight(.semibold))
                    .padding(.horizontal, 7).padding(.vertical, 2)
                    .background(Capsule().fill(ForkColor.toneFill(.approval)))
                    .foregroundStyle(ForkColor.tone(.approval))
                    .accessibilityLabel("Auto-approve is on for this project")
                    .accessibilityIdentifier("gatewayAutoApprove.\(section.id)")
            }
            Spacer(minLength: 8)
            if let git, section.project != nil, git.supportsGit {
                GitHomeChip(store: git, projectId: section.id)
            }
        }
        .foregroundStyle(.secondary)
        .padding(.horizontal, SidebarStyle.rowHorizontalPadding)
        .padding(.top, 6)
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("gatewayProject.\(section.id)")
        .contextMenu {
            if let project = section.project {
                if project.autoApprove {
                    Button {
                        Task { await home.setAutoApprove(projectId: project.id, enabled: false) }
                    } label: {
                        Label("Turn off auto-approve", systemImage: "shield")
                    }
                    .accessibilityIdentifier("gatewayAutoApproveOff.\(project.id)")
                } else {
                    Button {
                        confirmingAutoApprove = true
                    } label: {
                        Label("Turn on auto-approve", systemImage: "checkmark.shield")
                    }
                    .accessibilityIdentifier("gatewayAutoApproveOn.\(project.id)")
                }
            }
        }
        .confirmationDialog("Auto-approve every tool call in \(section.title)?", isPresented: $confirmingAutoApprove, titleVisibility: .visible) {
            Button("Turn on auto-approve", role: .destructive) {
                if let project = section.project {
                    Task { await home.setAutoApprove(projectId: project.id, enabled: true) }
                }
            }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("The gateway will allow every tool call this project's agent asks for, with no prompt on your devices. This includes running commands and editing files. You can turn it off here at any time.")
        }
    }
}

/// The gateway's code sessions in one list, newest first (D-152). Rows open the session through `open`.
struct SidebarGatewaySections: View {
    @ObservedObject var home: GatewayHomeModel
    let search: String
    /// Stop, stop agent and the stalled notice (D-106). Its prompts are shown by the root view.
    let actions: GatewaySessionActions
    /// The gateway connection's colour and whether it is open (D-113). Every row of this gateway shares them.
    var serverColour: Color?
    var isConnected: Bool?
    /// The runners the gateway lists. With two or more, session rows show their runner (per-session runner).
    var runners: [GatewayRunner] = []
    let open: (String) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            if let message = home.errorMessage {
                Label(message, systemImage: "exclamationmark.triangle")
                    .font(.footnote)
                    .foregroundStyle(.orange)
                    .padding(.horizontal, SidebarStyle.rowHorizontalPadding)
                    .accessibilityIdentifier("gatewayHomeError")
            }
            let sections = home.sections(search: search).filter { !($0.project?.isProductivityWorkspace ?? false) }
            if sections.isEmpty && home.hasLoaded {
                Text(search.isEmpty ? "No projects yet. Register one on the gateway to start a session." : "No matching sessions")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: .infinity)
                    .padding(.top, 28)
                    .accessibilityIdentifier("gatewayHomeEmpty")
            }
            let rows = sections
                .flatMap { section in section.sessions.map { (section: section, session: $0) } }
                .sorted { ($0.session.lastActivityDate ?? .distantPast) > ($1.session.lastActivityDate ?? .distantPast) }
            if rows.isEmpty && !sections.isEmpty {
                Text("No sessions yet")
                    .font(.footnote)
                    .foregroundStyle(ForkColor.textSecondary)
                    .padding(.horizontal, SidebarStyle.rowHorizontalPadding)
                    .padding(.vertical, SidebarStyle.rowVerticalPadding)
            }
            VStack(alignment: .leading, spacing: 2) {
                ForEach(rows, id: \.session.sessionId) { row in
                    let session = row.session
                    VStack(alignment: .leading, spacing: 0) {
                        Button { open(session.sessionId) } label: {
                            SidebarSessionRow(
                                title: session.title ?? SessionTitle.untitled,
                                status: ForkStatusKind(session.status),
                                unread: session.unread,
                                isHighlighted: session.status == .running,
                                secondary: [row.section.title,
                                            GatewaySessionRunnerRules.sessionLabel(session, project: row.section.project, runners: runners)]
                                    .compactMap { $0 }
                                    .joined(separator: ", "),
                                showsIcon: false
                            )
                            .overlay(alignment: .bottom) {
                                GatewayContextBar(usage: home.usage[session.sessionId])
                            }
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("gatewaySession.\(session.sessionId)")
                        .contextMenu {
                            sessionActions(session, agentRunning: home.agentState(for: row.section.id) == .running)
                        }
                        if GatewayStopRules.showsStalledBadge(session) {
                            GatewayStalledBadge(sessionId: session.sessionId) { actions.explainStalled() }
                        }
                    }
                }
            }
        }
    }
}

extension SidebarGatewaySections {
    /// Stop a turn, and stop the project's agent. The agent stop always asks first (D-106).
    @ViewBuilder
    fileprivate func sessionActions(_ session: GatewaySession, agentRunning: Bool) -> some View {
        if GatewayStopRules.canStopTurn(session.status) {
            Button {
                Task { await actions.stopTurn(sessionId: session.sessionId) }
            } label: {
                Label("Stop", systemImage: "stop.circle")
            }
            .accessibilityIdentifier("gatewaySessionStop.\(session.sessionId)")
        }
        if GatewayStopRules.canStopTurn(session.status) || agentRunning {
            Button(role: .destructive) {
                Task { await actions.requestAgentStop(sessionId: session.sessionId) }
            } label: {
                Label("Stop agent", systemImage: "power")
            }
            .accessibilityIdentifier("gatewayAgentStop.\(session.sessionId)")
        }
        // A running session cannot be deleted: the gateway refuses it, so the item is off until the turn ends.
        Button(role: .destructive) {
            actions.requestDelete(sessionId: session.sessionId, title: session.title)
        } label: {
            Label(GatewayDeleteCopy.button, systemImage: "trash")
        }
        .disabled(GatewayStopRules.canStopTurn(session.status))
        .accessibilityIdentifier("gatewaySessionDelete.\(session.sessionId)")
    }
}

/// The "Stalled" flag under a gateway session row (D-106). Tapping it explains the flag. It stops nothing.
struct GatewayStalledBadge: View {
    let sessionId: String
    let explain: () -> Void

    var body: some View {
        HStack(spacing: 0) {
            Button(action: explain) {
                Label(GatewayStopCopy.stalledTitle, systemImage: "pause.circle.fill")
                    .font(.caption.weight(.semibold))
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3)
                    .background(Capsule().fill(ForkColor.toneFill(.approval)))
                    .foregroundStyle(ForkColor.tone(.approval))
            }
            .buttonStyle(.plain)
            .accessibilityLabel("Stalled. Tap for details.")
            .accessibilityIdentifier("gatewayStalled.\(sessionId)")
            Spacer(minLength: 0)
        }
        .padding(.horizontal, SidebarStyle.rowHorizontalPadding)
        .padding(.bottom, 6)
    }
}

/// The "Projects" row's sheet: every registered project, with its session count. Choosing one closes the
/// sheet and scrolls the home to that project's group.
struct SidebarProjectsSheet: View {
    @ObservedObject var home: GatewayHomeModel
    let onPick: (String) -> Void
    let onClose: () -> Void

    var body: some View {
        NavigationStack {
            List(home.projects) { project in
                let count = home.sessions.filter { $0.projectId == project.id }.count
                Button {
                    onPick(project.id)
                } label: {
                    HStack(spacing: 12) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(project.name)
                                .foregroundStyle(.primary)
                                .lineLimit(1)
                            Text(project.path)
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                        Spacer(minLength: 8)
                        Text(count == 1 ? "1 session" : "\(count) sessions")
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                    }
                }
                .accessibilityIdentifier("sidebarProject.\(project.id)")
            }
            .navigationTitle("Projects")
#if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
#endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Done", action: onClose)
                }
            }
        }
    }
}
