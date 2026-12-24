import SwiftUI

/// Routines (plan 6.13): the state of every routine, with run marks, a switch and a delete.
struct RoutinesView: View {
    @StateObject private var model: RoutinesModel
    private let service: any ProductivityService
    private let gate: any ProductivityGate
    @State private var openedRoutine: String?
    @State private var buildingRoutine = false
    @State private var width: CGFloat = 0
    @Environment(\.dynamicTypeSize) private var typeSize
    /// Opens the session of a run. Without it the week view offers no link.
    private let openSession: ((String) -> Void)?

    /// The week grid needs room for seven days. Large text keeps the list.
    private var isWide: Bool { width >= 700 && !typeSize.isAccessibilitySize }

    init(service: any ProductivityService, gate: any ProductivityGate = BiometricProductivityGate(),
         openSession: ((String) -> Void)? = nil) {
        self.openSession = openSession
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
            .toolbar {
                if !isWide {
                    ToolbarItem(placement: .topBarTrailing) {
                        Button {
                            buildingRoutine = true
                        } label: {
                            Image(systemName: "plus")
                                .forkHitTarget()
                        }
                        .accessibilityLabel("New routine")
                    }
                }
            }
            .safeAreaInset(edge: .bottom) {
                if !isWide {
                    Button {
                        buildingRoutine = true
                    } label: {
                        Label("New routine", systemImage: "plus")
                            .frame(maxWidth: .infinity)
                    }
                    .prodPrimaryButton()
                    .padding(ForkSpacing.s16)
                    .background(ForkColor.page)
                }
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
            .task { await model.load() }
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
                        buildingRoutine = true
                    } label: {
                        Label("New routine", systemImage: "plus")
                    }
                    .prodPrimaryButton()
                    .forkPageRow()
                }
            }
            .forkCardList()
        case .loaded where isWide:
            RoutineWeekView(model: model, open: { openedRoutine = $0 }, newRoutine: { buildingRoutine = true },
                            openSession: openSession) { banners }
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
                Section {
                    RunMarkLegend()
                        .padding(.vertical, ForkSpacing.s4)
                        .forkPageRow()
                }
            }
            .forkCardList()
        }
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
