import SwiftUI
import ACPClient

/// What the Code root shows in the main area (PLAN 16.3). Pure, so the three states are tested without a view.
struct CodeSessionsPresentation: Equatable {
    enum Content: Equatable {
        case list
        case empty
        case offline
        case loading
    }

    let content: Content
    /// Shown when the list comes from the copy on this phone because the gateway cannot be reached.
    let showsOfflineNote: Bool

    static func make(isConnected: Bool, sessionCount: Int, hasLoaded: Bool = true) -> CodeSessionsPresentation {
        if sessionCount > 0 {
            return CodeSessionsPresentation(content: .list, showsOfflineNote: !isConnected)
        }
        guard isConnected else { return CodeSessionsPresentation(content: .offline, showsOfflineNote: false) }
        return CodeSessionsPresentation(content: hasLoaded ? .empty : .loading, showsOfflineNote: false)
    }
}

/// The Code tab's root in the main area: New session and the gateway's code sessions (D-156).
struct CodeSessionsView: View {
    @ObservedObject var home: GatewayHomeModel
    /// Code approvals are answered from here: the tab's badge counts them.
    @ObservedObject var approvals: ApprovalsInboxModel
    let isConnected: Bool
    let actions: GatewaySessionActions
    let serverColour: Color
    let runners: [GatewayRunner]
    /// Projects in the productivity workspace are left out: they belong to Productivity.
    let workspaceIds: Set<String>
    /// The workspace's stored proposals, when the gateway has the workspace (nil otherwise).
    var productivityService: (any ProductivityService)? = nil
    let onNewSession: () -> Void
    let onCustomDirectory: () -> Void
    let onOpen: (String) -> Void

    @State private var showingApprovals = false

    private var codeSessionCount: Int {
        home.sessions.filter { !workspaceIds.contains($0.projectId) }.count
    }

    var body: some View {
        let presentation = CodeSessionsPresentation.make(
            isConnected: isConnected, sessionCount: codeSessionCount, hasLoaded: home.hasLoaded
        )
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                ApprovalsBanner(inbox: approvals, excluding: workspaceIds) { showingApprovals = true }

                SidebarNewSessionRow(
                    isConnected: isConnected,
                    onNewSession: onNewSession,
                    onCustomDirectory: onCustomDirectory
                )

                if presentation.showsOfflineNote {
                    Text("The gateway cannot be reached. Showing the copy on this phone.")
                        .font(.footnote)
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityIdentifier("codeSessionsOfflineNote")
                }

                // The list shows its own error.
                if presentation.content != .list, let message = home.errorMessage {
                    Label(message, systemImage: "exclamationmark.triangle")
                        .font(.footnote)
                        .foregroundStyle(.orange)
                        .accessibilityIdentifier("codeSessionsError")
                }

                switch presentation.content {
                case .list:
                    SidebarGatewaySections(
                        home: home,
                        search: "",
                        actions: actions,
                        serverColour: serverColour,
                        isConnected: isConnected,
                        runners: runners,
                        open: onOpen
                    )
                case .empty:
                    Text("No sessions yet. Start one with New session.")
                        .font(.subheadline)
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityIdentifier("codeSessionsEmpty")
                case .loading:
                    if home.errorMessage == nil {
                        ProgressView("Loading sessions...")
                            .frame(maxWidth: .infinity)
                            .accessibilityIdentifier("codeSessionsLoading")
                    }
                case .offline:
                    Text("Connect to the gateway to see your sessions.")
                        .font(.subheadline)
                        .foregroundStyle(ForkColor.textSecondary)
                        .accessibilityIdentifier("codeSessionsOffline")
                }
            }
            .padding(16)
        }
        .background(ForkColor.page)
        .refreshable {
            async let list: Void = home.refresh()
            async let waiting: Void = approvals.refresh()
            _ = await (list, waiting)
        }
        .sheet(isPresented: $showingApprovals) {
            ApprovalsInboxView(
                inbox: approvals,
                projects: home.projects,
                sessions: home.sessions,
                service: productivityService,
                onClose: { showingApprovals = false }
            )
        }
    }
}
