import SwiftUI

// Builder: describe (docs/design/productivity-area-plan.md, 6.9; docs/design/routine-model-draft.md, section 10).
// Starts a routine from words or a template, then pushes the review for the draft. The draft is never enabled here.

struct RoutineBuilderView: View {
    @StateObject private var model: RoutineBuilderModel
    private let service: any ProductivityService
    private let gate: any ProductivityGate

    /// `sourceServerIds` are the servers of the session the routine was started from, when the caller knows them.
    init(
        service: any ProductivityService,
        gate: any ProductivityGate = BiometricProductivityGate(),
        sourceServerIds: [String] = []
    ) {
        self.service = service
        self.gate = gate
        _model = StateObject(wrappedValue: RoutineBuilderModel(service: service, sourceServerIds: sourceServerIds))
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: ForkSpacing.s16) {
                Text("What should happen, and when?")
                    .font(.title2.weight(.semibold))
                    .accessibilityAddTraits(.isHeader)

                TextEditor(text: $model.text)
                    .frame(minHeight: 160)
                    .padding(ForkSpacing.s8)
                    .background(RoundedRectangle(cornerRadius: 12).fill(ForkColor.surfaceRow))
                    .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Color.secondary.opacity(0.4)))
                    .accessibilityLabel("What should happen, and when?")

                Text("A model drafts the routine from your words, with only the servers you pick. It is saved turned off, and you review it next.")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)

                serverPicker

                HStack {
                    if model.isOverLimit {
                        Label("Shorten it to 4,000 characters.", systemImage: "exclamationmark.triangle")
                            .font(ForkType.rowMeta)
                    }
                    Spacer()
                    Text("\(model.characterCount) of 4,000")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }

                Text("Or start from")
                    .font(ForkType.sectionHeader)
                    .foregroundStyle(ForkColor.textSecondary)
                    .accessibilityAddTraits(.isHeader)

                templateList
                status
            }
            .padding()
        }
        .navigationTitle("New routine")
        .navigationBarTitleDisplayMode(.inline)
        .safeAreaInset(edge: .bottom) {
            Button { model.startDraft() } label: {
                Text("Draft the routine")
                    .frame(maxWidth: .infinity, minHeight: 44)
            }
            .prodPrimaryButton()
            .disabled(!model.canDraft)
            .padding()
            .background(.bar)
        }
        .navigationDestination(item: $model.draftedRoutineId) { routineId in
            RoutineReviewView(service: service, routineId: routineId, gate: gate)
        }
        .task { await model.loadTemplates() }
        .task { await model.loadServers() }
        .task { await model.watchDraft() }
    }

    /// The servers the routine may use. None is chosen by default, so a routine has no tools until the owner picks some.
    @ViewBuilder private var serverPicker: some View {
        VStack(alignment: .leading, spacing: ForkSpacing.s8) {
            Text("Servers it may use")
                .font(ForkType.sectionHeader)
                .foregroundStyle(ForkColor.textSecondary)
                .accessibilityAddTraits(.isHeader)
            if let failure = model.serversFailed {
                Label(failure, systemImage: "exclamationmark.triangle").font(ForkType.rowMeta)
            } else if model.servers.isEmpty {
                Text("No servers on your gateway yet.")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            } else {
                VStack(spacing: 0) {
                    ForEach(model.servers) { server in
                        let chosen = model.selectedServerIds.contains(server.id)
                        Button { model.toggleServer(server.id) } label: {
                            HStack(spacing: ForkSpacing.s12) {
                                Image(systemName: chosen ? "checkmark.circle.fill" : "circle")
                                    .foregroundStyle(chosen ? ForkColor.tone(.accent) : ForkColor.textSecondary)
                                    .accessibilityHidden(true)
                                Text(verbatim: server.name).font(ForkType.rowTitle)
                                Spacer()
                            }
                            .padding(.horizontal, ForkSpacing.rowHorizontal)
                            .padding(.vertical, ForkSpacing.rowVertical)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .forkHitTarget()
                        .accessibilityElement(children: .combine)
                        .accessibilityAddTraits(chosen ? .isSelected : [])
                        .disabled(model.phase == .drafting)
                    }
                }
                .background(RoundedRectangle(cornerRadius: 12).fill(ForkColor.surfaceRow))
                Text("A routine with no servers has no tools. A routine never loosens your tool rules.")
                    .font(ForkType.rowMeta)
                    .foregroundStyle(ForkColor.textSecondary)
            }
        }
    }

    @ViewBuilder private var templateList: some View {
        if let failure = model.templatesFailed {
            Label(failure, systemImage: "exclamationmark.triangle")
                .font(ForkType.rowMeta)
        } else {
            VStack(spacing: 0) {
                ForEach(model.templates) { template in
                    Button { model.choose(template) } label: {
                        HStack(spacing: ForkSpacing.s12) {
                            Image(systemName: glyph(for: template.id))
                                .foregroundStyle(ForkColor.tone(.accent))
                                .accessibilityHidden(true)
                            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                                Text(verbatim: template.name).font(ForkType.rowTitle)
                                Text(verbatim: template.detail)
                                    .font(ForkType.rowMeta)
                                    .foregroundStyle(ForkColor.textSecondary)
                            }
                            Spacer()
                            Image(systemName: "chevron.right")
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                        .padding(.horizontal, ForkSpacing.rowHorizontal)
                        .padding(.vertical, ForkSpacing.rowVertical)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .forkHitTarget()
                    .accessibilityElement(children: .combine)
                    .disabled(model.phase == .drafting)
                }
            }
            .background(RoundedRectangle(cornerRadius: 12).fill(ForkColor.surfaceRow))
        }
    }

    private func glyph(for templateId: String) -> String {
        switch templateId {
        case "morning": return "sun.max"
        case "chaser": return "envelope"
        case "week": return "calendar"
        default: return "doc.text"
        }
    }

    @ViewBuilder private var status: some View {
        switch model.phase {
        case .idle:
            EmptyView()
        case .drafting:
            VStack(alignment: .leading, spacing: ForkSpacing.s8) {
                HStack(spacing: ForkSpacing.s12) {
                    ProgressView()
                    TimelineView(.periodic(from: .now, by: 1)) { context in
                        Text(draftingText(now: context.date))
                            .font(ForkType.rowMeta)
                            .monospacedDigit()
                    }
                    Spacer()
                    Button("Cancel") { Task { await model.cancelDraft() } }
                        .forkHitTarget()
                }
                if let notice = model.cancelNotice {
                    Label(notice, systemImage: "exclamationmark.triangle").font(ForkType.rowMeta)
                }
            }
        case .failed(let message):
            VStack(alignment: .leading, spacing: ForkSpacing.s8) {
                Label(message, systemImage: "exclamationmark.triangle")
                if model.canUsePlainDraft {
                    Button("Use plain draft") { Task { await model.draftPlain() } }
                        .forkHitTarget()
                    Text("Saves your words as they are, with no servers, turned off.")
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
            }
        case .offline:
            Label(ProductivityError.offline.message, systemImage: "wifi.slash")
        }
    }

    private func draftingText(now: Date) -> String {
        guard let started = model.draftStartedAt else { return "Drafting." }
        return "Drafting, \(RoutineBuilderModel.elapsedText(from: started, to: now)). This can take a few minutes."
    }
}
