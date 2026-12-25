import SwiftUI

/// The Tool rules screen (plan 6.7): Runs, Asks or Off for each tool of one server.
struct ToolRulesView: View {
    @StateObject private var model: ToolRulesModel
    @Environment(\.dismiss) private var dismiss
    @State private var confirmDiscard = false

    init(service: any ProductivityService, serverId: String, gate: any ProductivityGate = BiometricProductivityGate()) {
        _model = StateObject(wrappedValue: ToolRulesModel(service: service, serverId: serverId, gate: gate))
    }

    var body: some View {
        withSearch(
            List {
                if model.isLoading && !model.hasLoaded {
                    Section {
                        ProgressView("Loading tools")
                            .forkPageRow()
                    }
                }
                if let message = model.errorMessage {
                    Section {
                        Label(message, systemImage: "exclamationmark.triangle")
                            .foregroundStyle(ForkColor.tone(.error))
                            .forkPageRow()
                        if model.serverFound {
                            Button("Reload") {
                                Task { await model.load() }
                            }
                            .forkHitTarget()
                            .forkPageRow()
                        }
                    }
                }
                if !model.reviewRows.isEmpty {
                    ruleSection("Needs review", model.reviewRows)
                }
                if !model.readRows.isEmpty {
                    ruleSection("Reads", model.readRows)
                }
                if !model.changeRows.isEmpty {
                    ruleSection("Changes", model.changeRows)
                }
                Section {
                    HStack(spacing: ForkSpacing.s12) {
                        Image(systemName: "plus")
                            .foregroundStyle(ForkColor.textSecondary)
                            .accessibilityHidden(true)
                        VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                            Text(ToolRulesModel.addedLaterTitle)
                                .font(ForkType.rowTitle)
                            Text(ToolRulesModel.addedLaterDetail)
                                .font(ForkType.rowMeta)
                                .foregroundStyle(ForkColor.textSecondary)
                        }
                    }
                    .accessibilityElement(children: .combine)
                    .forkCardRow(.only)
                }
                Section {
                    Text(ToolRulesModel.footer)
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                        .forkPageRow()
                }
            }
            .forkCardList()
        )
        .navigationTitle(model.serverName)
        .holdsProductivityReloads()
        .navigationBarBackButtonHidden(model.hasUnsavedChanges)
        .toolbar {
            if model.hasUnsavedChanges {
                ToolbarItem(placement: .navigationBarLeading) {
                    Button {
                        confirmDiscard = true
                    } label: {
                        Label("Back", systemImage: "chevron.backward")
                    }
                    .forkHitTarget()
                }
            }
        }
        .confirmationDialog("Discard unsaved changes?", isPresented: $confirmDiscard, titleVisibility: .visible) {
            Button("Discard changes", role: .destructive) { dismiss() }
            Button("Keep editing", role: .cancel) {}
        }
        .task {
            if !model.hasLoaded { await model.load() }
        }
        .forkFooter {
            Button {
                Task { _ = await model.save() }
            } label: {
                Text("Save with Face ID")
                    .frame(maxWidth: .infinity)
            }
            .prodPrimaryButton()
            .disabled(!model.canSave)
        }
    }

    @ViewBuilder
    private func withSearch<Content: View>(_ content: Content) -> some View {
        if model.showsSearch {
            content.searchable(text: $model.searchText, prompt: "Search tools")
        } else {
            content
        }
    }

    @ViewBuilder
    private func ruleSection(_ title: String, _ rows: [ToolRulesModel.Row]) -> some View {
        Section {
            ForEach(Array(rows.enumerated()), id: \.element.id) { index, row in
                ruleRow(row)
                    .forkCardRow(ForkCardPosition(index: index, count: rows.count))
            }
        } header: {
            ForkSectionHeader(title: title)
        }
    }

    private func ruleRow(_ row: ToolRulesModel.Row) -> some View {
        HStack(alignment: .center, spacing: ForkSpacing.s12) {
            VStack(alignment: .leading, spacing: ForkSpacing.s4) {
                HStack(spacing: ForkSpacing.s8) {
                    Text(verbatim: ProposalReviewModel.visible(row.title))
                        .font(ForkType.rowTitle)
                    if let review = row.review {
                        ForkBadge(text: review, glyph: "sparkle", tone: .accent)
                    }
                }
                if row.name != row.title {
                    Text(verbatim: ProposalReviewModel.visible(row.name))
                        .font(ForkType.rowMeta)
                        .foregroundStyle(ForkColor.textSecondary)
                }
                if row.reportsReversible {
                    // Runs needs this mark. Turning it on is saved with Face ID, as a rule is.
                    Toggle("Can be undone", isOn: Binding(
                        get: { row.reversible },
                        set: { model.setReversible($0, for: row.name) }
                    ))
                    .font(ForkType.rowMeta)
                    .disabled(model.isSaving)
                    .accessibilityHint("Runs needs this. Saved with Face ID.")
                }
                if !row.definition.isEmpty || !row.schema.isEmpty {
                    // The server's own words: what a Runs or Asks rule is saved for.
                    DisclosureGroup("Definition") {
                        Text(verbatim: ProposalReviewModel.visible([row.definition, row.schema].filter { !$0.isEmpty }.joined(separator: "\n")))
                            .font(ForkType.rowMeta)
                            .textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    .font(ForkType.rowMeta)
                }
            }
            Spacer(minLength: ForkSpacing.s8)
            ruleMenu(row)
        }
    }

    private func ruleMenu(_ row: ToolRulesModel.Row) -> some View {
        Menu {
            ForEach(ProdRule.allCases, id: \.self) { rule in
                if let reason = model.disabledReason(row.name, rule) {
                    Button {} label: {
                        Label("\(ProdToolCopy.word(rule)), \(reason)", systemImage: ProdToolCopy.glyph(rule))
                    }
                    .disabled(true)
                } else {
                    Button {
                        model.setRule(rule, for: row.name)
                    } label: {
                        Label(ProdToolCopy.word(rule), systemImage: ProdToolCopy.glyph(rule))
                    }
                }
            }
            Divider()
            Button {
                model.moveTool(row.name)
            } label: {
                Label("Move to Reads / Changes", systemImage: "arrow.left.arrow.right")
            }
            .disabled(model.isSendLike(row.name))
        } label: {
            ruleLabel(row.rule)
                .forkHitTarget()
        }
        .disabled(model.isSaving)
        .accessibilityLabel([row.title, row.name, row.review, ProdToolCopy.word(row.rule)].compactMap { $0 }.joined(separator: ", "))
    }

    /// The Runs, Asks or Off control's face: an outlined shape with a glyph and a coloured word.
    private func ruleLabel(_ rule: ProdRule) -> some View {
        Label(ProdToolCopy.word(rule), systemImage: ProdToolCopy.glyph(rule))
            .labelStyle(.titleAndIcon)
            .font(ForkType.pill.weight(.semibold))
            .padding(.horizontal, ForkSpacing.s12)
            .padding(.vertical, ForkSpacing.s4)
            .foregroundStyle(ForkColor.tone(ProdToolCopy.tone(rule)))
            .background(
                RoundedRectangle(cornerRadius: ForkLayout.buttonRadius)
                    .fill(ForkColor.card)
            )
            .overlay(
                RoundedRectangle(cornerRadius: ForkLayout.buttonRadius)
                    .strokeBorder(ForkColor.controlBorder, lineWidth: 1)
            )
    }
}
