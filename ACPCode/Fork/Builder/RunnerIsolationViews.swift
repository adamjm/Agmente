import SwiftUI
import ACPClient

/// A runner's name with its isolation level in words (D-167). An unknown level shows only the name.
struct RunnerIsolationLabel: View {
    let runner: GatewayRunner
    /// Shown instead of the runner's own name, when the caller has a plainer one.
    var title: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title ?? runner.name)
            if let level = GatewayIsolationLevel(wire: runner.isolation) {
                Text(level.label)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityIdentifier("runnerIsolation.\(runner.id)")
            }
        }
    }
}

/// The one-line note shown when a project's runners differ in level (D-167).
struct ProjectIsolationNote: View {
    let runners: [GatewayRunner]

    var body: some View {
        if let note = GatewayRunnerIsolation.projectNote(levels: runners.map { GatewayIsolationLevel(wire: $0.isolation) }) {
            Text(note)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
                .accessibilityIdentifier("projectIsolationNote")
        }
    }
}

/// The builder's wiring from the selected gateway connection: whether it is offered, its runners that may run the
/// workspace, and a snapshot of the connection for one screen. Nothing here outlives a server change: a screen
/// takes `connection` when it opens, and it is nil while the gateway is not connected.
@MainActor
final class BuilderAvailability: ObservableObject {
    static let shared = BuilderAvailability()

    @Published private(set) var offered = false
    /// The gateway's runners that may run the productivity workspace (D-164). The assistant offers them as a menu.
    @Published private(set) var productivityRunners: [GatewayRunner] = []
    private var provider: () -> BuilderConnection? = { nil }

    func update(offered: Bool, runners: [GatewayRunner] = [], connection: @escaping () -> BuilderConnection?) {
        self.offered = offered
        productivityRunners = runners.filter(\.productivity)
        provider = connection
    }

    /// The connection of the selected server right now, or nil when it is not connected.
    var connection: BuilderConnection? { provider() }
}

/// The sheet opened from "New routine" > "Build with an agent", or from "Change with an agent". After a start it
/// hands the first message to the New Session sheet (through `BuilderHandoff`) and closes.
struct BuilderStartSheet: View {
    var routineId: String?
    var showsStart = true
    var initialReview: String?
    let onDone: () -> Void
    /// Taken once, when the sheet opens: a redraw must not swap the server under a review.
    @State private var connection = BuilderAvailability.shared.connection

    var body: some View {
        NavigationStack {
            if let connection {
                BuilderStartView(
                    connection: connection,
                    routineId: routineId,
                    showsStart: showsStart,
                    initialReview: initialReview,
                    onStarted: {
                        NotificationCenter.default.post(name: BuilderHandoff.openSession, object: nil)
                        onDone()
                    },
                    onRehearse: { routineId in
                        onDone()
                        BuilderHandoff.requestRoutine(routineId)
                    }
                )
                .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Close", action: onDone) } }
            } else {
                Text("Connect to the gateway first.").padding()
            }
        }
    }
}

/// The bar above the composer of a session in the Agents project (plan 25.2). It opens the agent this session
/// built when it is known, the only agent in progress, or else the list.
struct BuilderImportBar: View {
    let onReview: () -> Void

    var body: some View {
        Button(action: onReview) {
            Label("Review and import", systemImage: "checkmark.seal")
                .frame(maxWidth: .infinity, minHeight: 44)
                .dynamicTypeSize(...DynamicTypeSize.accessibility2)
        }
        .buttonStyle(.bordered)
        .padding(.horizontal, ForkSpacing.s16)
        .accessibilityIdentifier("builderReviewBar")
    }
}

/// The sheet behind the import bar: the review of the session's own agent, or the list of agents in progress.
struct BuilderSessionReviewSheet: View {
    let serverId: UUID
    let sessionId: String
    let onDone: () -> Void

    var body: some View {
        BuilderStartSheet(showsStart: false, initialReview: BuilderHandoff.slug(serverId: serverId, sessionId: sessionId), onDone: onDone)
    }
}
