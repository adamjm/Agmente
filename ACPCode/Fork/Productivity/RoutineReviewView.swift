import SwiftUI

// Builder: review (docs/design/productivity-area-plan.md, 6.10). The view renders `RoutineReviewModel`.

struct RoutineReviewView: View {
    @StateObject private var model: RoutineReviewModel
    private let service: any ProductivityService
    private let routineId: String
    private let gate: any ProductivityGate
    @State private var editingSchedule = false
    @State private var changingWithAgent = false
    @State private var editingLimits = false
    @State private var showingTools = false
    @State private var showingFiles = false
    /// An agent that can run commands, waiting for the person's answer (fix 1). Nothing is saved until "Use it".
    @State private var pendingShellRunner: String?
    /// Held here so leaving the rehearsal and coming back does not rehearse again.
    @StateObject private var rehearsal: RehearsalModel

    init(service: any ProductivityService, routineId: String, gate: any ProductivityGate = BiometricProductivityGate()) {
        self.service = service
        self.routineId = routineId
        self.gate = gate
        _model = StateObject(wrappedValue: RoutineReviewModel(service: service, routineId: routineId, gate: gate))
        _rehearsal = StateObject(wrappedValue: RehearsalModel(service: service, routineId: routineId))
    }

    var body: some View {
        Group {
            switch model.phase {
            case .loading:
                ProgressView("Loading the routine")
            case .failed(let message):
                VStack(spacing: ForkSpacing.s16) {
                    Label(message, systemImage: "exclamationmark.triangle")
                    Button("Try again") { Task { await model.load() } }
                        .forkHitTarget()
                }
                .padding()
            case .ready:
                content
            }
        }
        .navigationTitle(model.routine?.name ?? "Routine")
        .navigationBarTitleDisplayMode(.inline)
        .task {
            await model.load()
            await model.loadShellRunner()
        }
        .toolbar {
            if BuilderAvailability.shared.offered, model.routine != nil {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("Change with an agent") { changingWithAgent = true }
                }
            }
        }
        .sheet(isPresented: $changingWithAgent) {
            BuilderStartSheet(routineId: model.routine?.id) { changingWithAgent = false }
        }
    }

    @ViewBuilder private var content: some View {
        if let routine = model.routine {
            List {
                Section {
                    Button { editingSchedule = true } label: {
                        ProdIconRow(glyph: "clock", title: routine.scheduleText,
                                    detail: routine.pausedReason ?? model.nextRunText, chevron: true)
                    }
                    .buttonStyle(.plain)
                    .forkHitTarget()
                    .forkCardRow(BuilderAvailability.shared.productivityRunners.isEmpty ? .only : .first)
                    runnerRow(routine)
                }

                if !model.warnings.isEmpty {
                    Section {
                        ForEach(Array(model.warnings.enumerated()), id: \.offset) { index, warning in
                            ProdIconRow(glyph: "exclamationmark.triangle", tone: .approval, title: warning)
                                .forkCardRow(ForkCardPosition(index: index, count: model.warnings.count))
                        }
                    }
                }

                Section {
                    ability("Reads and runs by itself", rule: .runs)
                        .forkCardRow(.first)
                    ability("Asks you every time", rule: .asks)
                        .forkCardRow(.middle)
                    ability("Never", rule: .off, extra: RoutineReviewModel.fixedNeverText)
                        .forkCardRow(.last)
                } header: {
                    HStack(alignment: .firstTextBaseline) {
                        ForkSectionHeader(title: "What it can do")
                        Button { showingTools = true } label: {
                            Text("All \(model.toolCount) tools")
                                .font(ForkType.rowMeta.weight(.semibold))
                                .underline()
                                .foregroundStyle(ForkColor.tone(.accent))
                                .forkHitTarget()
                        }
                        .buttonStyle(.plain)
                        .textCase(nil)
                    }
                }

                Section {
                    limitRow(glyph: "clock", title: "Unanswered actions expire",
                             detail: "After \(routine.expiryHours) \(routine.expiryHours == 1 ? "hour" : "hours"), with nothing done",
                             position: .first)
                    limitRow(glyph: "slider.horizontal.3",
                             title: "\(routine.runMinutes) \(routine.runMinutes == 1 ? "minute" : "minutes"), \(routine.maxActions) \(routine.maxActions == 1 ? "action" : "actions")",
                             detail: "For each run",
                             position: routine.modelText.isEmpty ? .last : .middle)
                    // The gateway sends no model name, so the row shows only when there is one.
                    if !routine.modelText.isEmpty {
                        ProdIconRow(glyph: "sun.max", tone: .neutral, title: routine.modelText,
                                    detail: model.isLocalModel ? "Mail text isn't sent to a cloud model" : nil)
                            .forkCardRow(.last)
                    }
                } header: {
                    ForkSectionHeader(title: "Limits")
                }
                .disabled(model.isSaving)

                Section {
                    Button { showingFiles = true } label: {
                        ProdIconRow(glyph: "doc", tone: .neutral, title: "agent.md and SKILL.md",
                                    detail: "The text the routine reads on each run", chevron: true)
                    }
                    .buttonStyle(.plain)
                    .forkHitTarget()
                    .forkCardRow()
                } header: {
                    ForkSectionHeader(title: "Files")
                }

                Section {
                    Button {
                        Task { await model.runNow() }
                    } label: {
                        ProdIconRow(glyph: "play", title: "Run now", detail: model.runMessage ?? model.runHint)
                    }
                    .buttonStyle(.plain)
                    .disabled(!model.canRunNow)
                    .forkCardRow()
                }

                if let message = model.saveMessage {
                    Section {
                        ProdIconRow(glyph: "exclamationmark.triangle", tone: .error, title: message)
                            .forkCardRow()
                    }
                }
            }
            .forkCardList()
            .listSectionSpacing(.compact)
            .forkFooter {
                NavigationLink {
                    RehearsalView(service: service, routineId: routineId, gate: gate,
                                  model: rehearsal)
                } label: {
                    Text("Rehearse now")
                        .frame(maxWidth: .infinity)
                }
                .prodPrimaryButton()
            }
            .navigationDestination(isPresented: $showingTools) {
                RoutineToolsNarrowingView(model: model)
            }
            .navigationDestination(isPresented: $showingFiles) {
                RoutineFilesView(service: service, routineId: routineId, gate: gate)
            }
            .sheet(isPresented: $editingSchedule) {
                RoutineScheduleEditor(routine: routine) { schedule in
                    await model.saveSchedule(schedule)
                }
            }
            .sheet(isPresented: $editingLimits) { limitsEditor }
        }
    }

    private func limitRow(glyph: String, title: String, detail: String, position: ForkCardPosition) -> some View {
        Button { editingLimits = true } label: {
            ProdIconRow(glyph: glyph, tone: .neutral, title: title, detail: detail)
        }
        .buttonStyle(.plain)
        .accessibilityHint("Changes the limits")
        .forkCardRow(position)
    }

    @ViewBuilder private var limitsEditor: some View {
        NavigationStack {
            Form {
                if let routine = model.routine {
                    Stepper(value: Binding(get: { routine.expiryHours }, set: { saveLimits(expiry: $0) }),
                            in: RoutineReviewModel.expiryHoursRange) {
                        Text("Actions expire after \(routine.expiryHours) h")
                    }
                    Stepper(value: Binding(get: { routine.runMinutes }, set: { saveLimits(runMinutes: $0) }),
                            in: RoutineReviewModel.runMinutesRange) {
                        Text("\(routine.runMinutes) min for each run")
                    }
                    Stepper(value: Binding(get: { routine.maxActions }, set: { saveLimits(maxActions: $0) }),
                            in: RoutineReviewModel.maxActionsRange) {
                        Text("\(routine.maxActions) actions for each run")
                    }
                }
                if let message = model.saveMessage {
                    Label(message, systemImage: "exclamationmark.triangle")
                }
            }
            .disabled(model.isSaving)
            .forkPage()
            .navigationTitle("Limits")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { editingLimits = false }
                }
            }
        }
        .presentationDetents([.medium])
    }

    /// One of the three ability groups. Its word comes first, so VoiceOver reads the rule.
    private func ability(_ title: String, rule: ProdRule, extra: String? = nil) -> some View {
        var parts = model.rows(rule).map { $0.tool.title }
        if let extra { parts.append(extra) }
        let detail = parts.isEmpty ? "None" : parts.joined(separator: ", ")
        return ProdIconRow(glyph: rule.routineGlyph, tone: rule == .runs ? .ok : rule == .asks ? .approval : .error,
                           title: title, detail: detail)
    }

    private func showsCommandsLine(_ routine: ProdRoutine) -> Bool {
        RoutineRunnerRules.showsReviewLine(current: routine.runner, shellId: model.shellRunnerId)
    }

    /// The agent of the routine: a menu with two or more productivity agents, else the one name (plan 26.3).
    /// The agent that can run commands says so in its label, and choosing it asks first (fix 1).
    @ViewBuilder private func runnerRow(_ routine: ProdRoutine) -> some View {
        let runners = BuilderAvailability.shared.productivityRunners
        let shellId = model.shellRunnerId
        if runners.count >= 2 {
            Picker("Agent", selection: Binding(
                get: { routine.runner ?? "" },
                set: { id in
                    guard !id.isEmpty else { return }
                    switch RoutineRunnerRules.action(chosen: id, current: routine.runner, shellId: shellId) {
                    case .save: Task { _ = await model.saveRunner(id) }
                    case .confirm: pendingShellRunner = id
                    case .unchanged: break
                    }
                }
            )) {
                if routine.runner == nil { Text("Standard").tag("") }
                ForEach(runners, id: \.id) { runner in
                    if runner.id == shellId {
                        Text(RoutineRunnerRules.label(name: runner.name, id: runner.id, shellId: shellId)).tag(runner.id)
                    } else {
                        RunnerIsolationLabel(runner: runner).tag(runner.id)
                    }
                }
            }
            .accessibilityIdentifier("routineRunner")
            .forkCardRow(showsCommandsLine(routine) ? .middle : .last)
            .confirmationDialog(RoutineRunnerRules.confirmTitle, isPresented: Binding(
                get: { pendingShellRunner != nil },
                set: { if !$0 { pendingShellRunner = nil } }
            ), titleVisibility: .visible) {
                Button(RoutineRunnerRules.useButton) {
                    if let id = pendingShellRunner { Task { _ = await model.saveRunner(id) } }
                    pendingShellRunner = nil
                }
                Button("Cancel", role: .cancel) { pendingShellRunner = nil }
            } message: {
                Text(RoutineRunnerRules.confirmText)
            }
            if RoutineRunnerRules.showsReviewLine(current: routine.runner, shellId: shellId) {
                Text(RoutineRunnerRules.reviewLine)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.tone(.approval))
                    .accessibilityIdentifier("routineRunnerCommandsLine")
                    .forkCardRow(.last)
            }
        } else if let runner = runners.first(where: { $0.id == routine.runner }) ?? runners.first {
            LabeledContent("Agent", value: RoutineRunnerRules.label(name: runner.name, id: runner.id, shellId: shellId))
                .accessibilityIdentifier("routineRunnerName")
                .forkCardRow(showsCommandsLine(routine) ? .middle : .last)
            if RoutineRunnerRules.showsReviewLine(current: routine.runner, shellId: shellId) {
                Text(RoutineRunnerRules.reviewLine)
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.tone(.approval))
                    .forkCardRow(.last)
            }
        }
    }

    private func saveLimits(expiry: Int? = nil, runMinutes: Int? = nil, maxActions: Int? = nil) {
        guard let routine = model.routine else { return }
        let hours = expiry ?? routine.expiryHours
        let minutes = runMinutes ?? routine.runMinutes
        let actions = maxActions ?? routine.maxActions
        Task { _ = await model.saveLimits(expiryHours: hours, runMinutes: minutes, maxActions: actions) }
    }
}
