import SwiftUI

// Builder: review (docs/design/productivity-area-plan.md, 6.10). The view renders `RoutineReviewModel`.

struct RoutineReviewView: View {
    @StateObject private var model: RoutineReviewModel
    private let service: any ProductivityService
    private let routineId: String
    private let gate: any ProductivityGate
    @State private var editingSchedule = false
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
        .task { await model.load() }
    }

    @ViewBuilder private var content: some View {
        if let routine = model.routine {
            List {
                Section {
                    Button { editingSchedule = true } label: {
                        HStack(spacing: ForkSpacing.s12) {
                            Image(systemName: "clock")
                                .foregroundStyle(ForkColor.tone(.accent))
                                .accessibilityHidden(true)
                            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                                Text(verbatim: routine.scheduleText).font(ForkType.rowTitle)
                                Text(verbatim: routine.pausedReason ?? model.nextRunText)
                                    .font(ForkType.rowMeta)
                                    .foregroundStyle(ForkColor.textSecondary)
                            }
                            Spacer(minLength: ForkSpacing.s8)
                            Image(systemName: "chevron.right")
                                .foregroundStyle(ForkColor.textSecondary)
                                .accessibilityHidden(true)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .forkHitTarget()
                } header: {
                    Text("Schedule")
                }

                if !model.warnings.isEmpty {
                    Section {
                        ForEach(model.warnings, id: \.self) { warning in
                            Label(warning, systemImage: "exclamationmark.triangle")
                        }
                    }
                }

                Section {
                    ability("Runs by itself", rule: .runs)
                    ability("Asks you every time", rule: .asks)
                    ability("Never", rule: .off, extra: RoutineReviewModel.fixedNeverText)
                    NavigationLink {
                        RoutineToolsNarrowingView(model: model)
                    } label: {
                        Text("All \(model.toolCount) tools")
                            .font(ForkType.rowTitle)
                            .forkHitTarget()
                    }
                } header: {
                    Text("What it can do")
                }

                Section {
                    Stepper(value: Binding(get: { routine.expiryHours }, set: { saveLimits(expiry: $0) }),
                            in: RoutineReviewModel.expiryHoursRange) {
                        limitText(title: "Unanswered actions expire",
                                  detail: "After \(routine.expiryHours) \(routine.expiryHours == 1 ? "hour" : "hours"), with nothing done")
                    }
                    Stepper(value: Binding(get: { routine.runMinutes }, set: { saveLimits(runMinutes: $0) }),
                            in: RoutineReviewModel.runMinutesRange) {
                        limitText(title: "\(routine.runMinutes) \(routine.runMinutes == 1 ? "minute" : "minutes")",
                                  detail: "For each run")
                    }
                    Stepper(value: Binding(get: { routine.maxActions }, set: { saveLimits(maxActions: $0) }),
                            in: RoutineReviewModel.maxActionsRange) {
                        limitText(title: "\(routine.maxActions) \(routine.maxActions == 1 ? "action" : "actions")",
                                  detail: "Proposals and writes in one run")
                    }
                    // The gateway sends no model name, so the row shows only when there is one.
                    if !routine.modelText.isEmpty {
                        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                            Text(verbatim: routine.modelText).font(ForkType.rowTitle)
                            if model.isLocalModel {
                                Text("Mail text isn't sent to a cloud model")
                                    .font(ForkType.rowMeta)
                                    .foregroundStyle(ForkColor.textSecondary)
                            }
                        }
                    }
                } header: {
                    Text("Limits")
                }
                .disabled(model.isSaving)

                Section {
                    Button {
                        Task { await model.runNow() }
                    } label: {
                        Text("Run now")
                            .font(ForkType.rowTitle)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .forkHitTarget()
                    }
                    .disabled(!model.canRunNow)
                    if let message = model.runMessage {
                        Label(message, systemImage: "info.circle")
                            .font(ForkType.rowMeta)
                    }
                } header: {
                    Text("Run")
                } footer: {
                    Text(verbatim: model.runHint)
                }

                Section {
                    NavigationLink {
                        RoutineFilesView(service: service, routineId: routineId, gate: gate)
                    } label: {
                        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                            Text("agent.md and SKILL.md").font(ForkType.rowTitle)
                            Text("The text the routine reads on each run")
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                        .forkHitTarget()
                    }
                } header: {
                    Text("Files")
                }

                if let message = model.saveMessage {
                    Section {
                        Label(message, systemImage: "exclamationmark.triangle")
                    }
                }
            }
            .safeAreaInset(edge: .bottom) {
                NavigationLink {
                    RehearsalView(service: service, routineId: routineId, gate: gate,
                                  model: rehearsal)
                } label: {
                    Text("Rehearse now")
                        .font(ForkType.rowTitle)
                        .frame(maxWidth: .infinity, minHeight: 44)
                }
                .prodPrimaryButton()
                .padding()
                .background(.bar)
            }
            .sheet(isPresented: $editingSchedule) {
                RoutineScheduleEditor(days: routine.days, times: routine.times) { days, times in
                    await model.saveSchedule(days: days, times: times)
                }
            }
        }
    }

    /// One of the three ability groups. Its word comes first, so VoiceOver reads the rule.
    private func ability(_ title: String, rule: ProdRule, extra: String? = nil) -> some View {
        var parts = model.rows(rule).map { $0.tool.title }
        if let extra { parts.append(extra) }
        let detail = parts.isEmpty ? "None" : parts.joined(separator: ", ")
        return VStack(alignment: .leading, spacing: ForkSpacing.s4) {
            Label {
                Text(title)
            } icon: {
                Image(systemName: rule.routineGlyph)
                    .foregroundStyle(ForkColor.tone(rule == .runs ? .ok : rule == .asks ? .approval : .error))
            }
            .font(ForkType.rowTitle)
            Text(verbatim: detail)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
        }
        .accessibilityElement(children: .combine)
    }

    private func limitText(title: String, detail: String) -> some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
            Text(verbatim: title).font(ForkType.rowTitle)
            Text(verbatim: detail)
                .font(ForkType.rowMeta)
                .foregroundStyle(ForkColor.textSecondary)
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
