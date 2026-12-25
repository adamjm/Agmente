import SwiftUI

/// Routines (plan 6.13): the state of every routine, with run marks, a switch and a delete.
struct RoutinesView: View {
    @StateObject private var model: RoutinesModel
    private let service: any ProductivityService
    private let gate: any ProductivityGate
    @State private var openedRoutine: String?
    @State private var buildingRoutine = false
    /// "New routine" asks how to start when the gateway offers the builder (plan 25.2).
    @State private var choosingStart = false
    @State private var buildingAgent = false
    @ObservedObject private var availability = BuilderAvailability.shared
    @State private var width: CGFloat = 0
    @Environment(\.dynamicTypeSize) private var typeSize
    /// Opens the session of a run. Without it the week view offers no link.
    private let openSession: ((String) -> Void)?
    /// The gateway's file source, on a gateway that lists `files2`. Nil hides "Files from this run" (FR-87).
    private let fileSource: ProjectFileSourceProvider?

    /// Opens the start choice when the builder is offered, else the describe screen as before.
    private func startNewRoutine() {
        if availability.offered { choosingStart = true } else { buildingRoutine = true }
    }

    /// The week grid needs room for seven days. Large text keeps the list.
    private var isWide: Bool { width >= 700 && !typeSize.isAccessibilitySize }

    init(service: any ProductivityService, gate: any ProductivityGate = BiometricProductivityGate(),
         openSession: ((String) -> Void)? = nil, fileSource: ProjectFileSourceProvider? = nil) {
        self.openSession = openSession
        self.fileSource = fileSource
        self.service = service
        self.gate = gate
        _model = StateObject(wrappedValue: RoutinesModel(service: service, gate: gate))
    }

    var body: some View {
        content
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
            .navigationTitle(isWide ? "" : "Routines")
            .navigationBarTitleDisplayMode(isWide ? .inline : .automatic)
            .navigationDestination(isPresented: $buildingRoutine) {
                RoutineBuilderView(service: service, gate: gate)
            }
            .navigationDestination(item: $openedRoutine) { id in
                RoutineReviewView(service: service, routineId: id, gate: gate)
            }
            // An alert, since "New routine" is a button in three places and a dialog would point at none of them.
            .alert("New routine", isPresented: $choosingStart) {
                Button("Build with an agent") { buildingAgent = true }
                Button("Describe it") { buildingRoutine = true }
                Button("Cancel", role: .cancel) {}
            } message: {
                Text("An agent can write its skills and tools in a coding session. Or describe a simple one in your own words.")
            }
            .sheet(isPresented: $buildingAgent) {
                BuilderStartSheet { buildingAgent = false }
            }
            .onReceive(NotificationCenter.default.publisher(for: BuilderHandoff.openRoutine)) { _ in
                if let id = BuilderHandoff.takeRoutine() { openedRoutine = id }
            }
            .forkFooter(shown: !isWide) {
                Button {
                    startNewRoutine()
                } label: {
                    Label("New routine", systemImage: "plus")
                        .frame(maxWidth: .infinity)
                }
                .prodPrimaryButton()
            }
            .confirmationDialog(
                "Delete routine?",
                isPresented: Binding(
                    get: { model.deleteCandidate != nil },
                    set: { if !$0 { model.cancelDelete() } }),
                titleVisibility: .visible,
                presenting: model.deleteCandidate
            ) { routine in
                Button("Delete \(routine.name)", role: .destructive) {
                    Task { await model.confirmDelete(routine) }
                }
                Button("Cancel", role: .cancel) {}
            } message: { routine in
                Text(verbatim: "\(routine.name) will be deleted. This cannot be undone.")
            }
            .task {
                if let id = BuilderHandoff.takeRoutine() { openedRoutine = id }
                await model.load()
            }
            .refreshable { await model.load() }
    }

    @ViewBuilder
    private var content: some View {
        switch model.state {
        case .loading:
            ProgressView()
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        case .failed(let text):
            VStack(spacing: ForkSpacing.s12) {
                Text(verbatim: text)
                    .foregroundStyle(ForkColor.textSecondary)
                Button { Task { await model.load() } } label: {
                    Text("Try again").forkHitTarget()
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .padding(ForkSpacing.s16)
        case .empty:
            List {
                banners
                Section {
                    Text("No routines yet")
                        .foregroundStyle(ForkColor.textSecondary)
                        .forkCardRow()
                } header: {
                    ForkSectionHeader(title: "Routines")
                }
                // The wide layout has no plus or bottom button, and no week grid to carry one yet.
                if isWide {
                    Button {
                        startNewRoutine()
                    } label: {
                        Label("New routine", systemImage: "plus")
                    }
                    .prodPrimaryButton()
                    .forkPageRow()
                }
            }
            .forkCardList()
        case .loaded where isWide:
            RoutineWeekView(model: model, open: { openedRoutine = $0 }, newRoutine: { startNewRoutine() },
                            openSession: openSession, fileSource: fileSource) { banners }
        case .loaded:
            List {
                banners
                if let next = model.nextRunText {
                    Text(verbatim: next)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                        .forkPageRow()
                }
                Section {
                    ForEach(Array(model.routines.enumerated()), id: \.element.id) { index, routine in
                        RoutineRow(model: model, routine: routine) { openedRoutine = routine.id }
                            .forkCardRow(ForkCardPosition(index: index, count: model.routines.count))
                    }
                }
                if let openSession, !recentRuns.isEmpty {
                    Section {
                        ForEach(Array(recentRuns.enumerated()), id: \.element.run.id) { index, item in
                            RecentRunRow(routine: item.routine, run: item.run, openSession: openSession, fileSource: fileSource)
                                .forkCardRow(ForkCardPosition(index: index, count: recentRuns.count))
                        }
                    } header: {
                        ForkSectionHeader(title: "Recent runs")
                    }
                }
                Section {
                    RunMarkLegend()
                        .padding(.vertical, ForkSpacing.s4)
                        .forkPageRow()
                }
            }
            .forkCardList()
        }
    }

    /// The newest runs that have a session, across every routine, newest first. The narrow layout opens them here.
    private var recentRuns: [(routine: ProdRoutine, run: ProdRun)] {
        model.routines
            .flatMap { routine in routine.runs.filter { $0.sessionId != nil }.map { (routine: routine, run: $0) } }
            .sorted { $0.run.started > $1.run.started }
            .prefix(10)
            .map { $0 }
    }

    @ViewBuilder
    private var banners: some View {
        if model.isOffline {
            Label {
                Text(verbatim: ProductivityError.offline.message)
                + Text(verbatim: " Showing saved routines. Switches are off until your Mac can be reached.")
            } icon: {
                Image(systemName: "wifi.slash")
            }
            .font(ForkType.rowMeta)
            .foregroundStyle(ForkColor.textSecondary)
            .forkPageRow()
        }
        if let notice = model.notice {
            Label {
                Text(verbatim: notice)
            } icon: {
                Image(systemName: "exclamationmark.triangle")
            }
            .font(ForkType.rowMeta)
            .foregroundStyle(ForkColor.tone(.error))
            .forkPageRow()
        }
    }
}

/// One run with a session: when it ran, how it ended, its chat and its files.
private struct RecentRunRow: View {
    let routine: ProdRoutine
    let run: ProdRun
    let openSession: (String) -> Void
    let fileSource: ProjectFileSourceProvider?

    var body: some View {
        if let sessionId = run.sessionId {
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                Button {
                    openSession(sessionId)
                } label: {
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text(verbatim: routine.name)
                            .font(ForkType.rowTitle)
                        Text(verbatim: "\(ProdFormat.day(run.started, in: routine.timeZone)) at \(ProdFormat.time(run.started, in: routine.timeZone)). \(run.mark.rawValue)")
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                        Label("Open this run", systemImage: "bubble.left")
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.buttonPrimary)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.plain)
                .accessibilityHint("Opens the chat of this run")
                if let source = fileSource?() {
                    RunFilesButton(runId: run.id, source: source)
                }
            }
        }
    }
}

/// One routine. The name block opens the review; the switch and the delete act on the routine itself.
private struct RoutineRow: View {
    @ObservedObject var model: RoutinesModel
    let routine: ProdRoutine
    let open: () -> Void
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            HStack(alignment: .center, spacing: ForkSpacing.s12) {
                Button {
                    open()
                } label: {
                    VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                        Text(verbatim: routine.name)
                            .font(ForkType.rowTitle)
                        Text(verbatim: routine.scheduleText)
                            .font(ForkType.rowMeta)
                            .foregroundStyle(ForkColor.textSecondary)
                        if RoutinesModel.isRunning(routine) {
                            HStack(spacing: ForkSpacing.s8) {
                                ProgressView().controlSize(.small)
                                Text("Running")
                                    .font(ForkType.rowMeta)
                                    .foregroundStyle(ForkColor.tone(.running))
                            }
                        }
                        if routine.lastRuns.isEmpty {
                            Text("No runs yet")
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        } else {
                            RunMarkRow(marks: routine.lastRuns)
                                .padding(.top, ForkSpacing.s4)
                        }
                        if !routine.isEnabled, let paused = routine.pausedReason {
                            Text(verbatim: paused)
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                        if !routine.isEnabled && routine.rehearsedVersion != routine.version {
                            Text("Rehearse it to turn it on.")
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)

                Toggle(isOn: Binding(
                    get: { routine.isEnabled },
                    set: { value in Task { await model.setEnabled(id: routine.id, enabled: value) } })
                ) {
                    Text(verbatim: routine.name)
                }
                    .tint(ForkColor.buttonPrimary)
                .labelsHidden()
                // Turning on needs this version rehearsed; the gateway refuses it otherwise.
                .disabled(!model.canToggle(routine) || (!routine.isEnabled && routine.rehearsedVersion != routine.version))
                .accessibilityLabel(Text(verbatim: "\(routine.name), \(routine.isEnabled ? "on" : "off")"))
                .forkHitTarget()
            }

            if let problem = routine.problem {
                problemBox(problem)
            }
        }
        .padding(.vertical, ForkSpacing.s4)
        // No destructive role: it animates the row away before the person has confirmed.
        .swipeActions(edge: .trailing) {
            if model.canToggle(routine) {
                Button {
                    model.requestDelete(routine)
                } label: {
                    Label("Delete", systemImage: "trash")
                }
                .tint(.red)
            }
        }
    }

    private func problemBox(_ problem: String) -> some View {
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: ForkSpacing.s8))
            : AnyLayout(HStackLayout(alignment: .top, spacing: ForkSpacing.s8))
        return VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            layout {
                Text(verbatim: problem)
                .font(ForkType.rowMeta.weight(.medium))
                .foregroundStyle(ForkColor.tone(.error))
                .frame(maxWidth: .infinity, alignment: .leading)
                if routine.signInHelp != nil {
                    Button {
                        model.toggleHelp(routine)
                    } label: {
                        Text(model.isHelpShown(routine) ? "Hide" : "Show how")
                            .forkHitTarget()
                    }
                    .buttonStyle(ForkButtonStyle(kind: .secondary, fillsWidth: false))
                }
            }
            if model.isHelpShown(routine), let help = routine.signInHelp {
                Text(verbatim: help)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textPrimary)
            }
        }
        .padding(ForkSpacing.s12)
        .background(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .fill(ForkColor.toneFill(.error))
        )
        .accessibilityElement(children: .contain)
    }
}
